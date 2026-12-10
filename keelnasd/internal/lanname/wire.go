// Package lanname answers this machine's names on the LAN, so that computers there find it by
// name without a DNS server (docs/11): LLMNR (RFC 4795; what Windows asks for a single-label
// name, over IPv4 and IPv6) and the NetBIOS name service (RFC 1002; what IPv4-only office
// devices and Windows' fallback ask). Only name queries are answered: no browsing, no datagram
// or session service. wire.go is the packets, responder.go the sockets and the uniqueness check.
package lanname

import (
	"encoding/binary"
	"net"
	"net/netip"
	"strings"
)

const (
	llmnrPort = 5355
	nbnsPort  = 137

	typeA    = 1
	typeAAAA = 28
	typeANY  = 255
	classIN  = 1

	nbTypeNB     = 0x20
	nbTypeNBSTAT = 0x21

	llmnrTTL = 30  // seconds, RFC 4795's default
	nbTTL    = 300 // seconds
)

// Addrs is the LAN interface as the answers need it.
type Addrs struct {
	V4  []netip.Prefix // each address with its prefix length
	V6  []netip.Addr   // without zone
	MAC net.HardwareAddr
}

var be = binary.BigEndian

// parseLLMNRQuery reads a standard LLMNR query with one question: its id, the name asked, the
// type and class, and where the question ends in p.
func parseLLMNRQuery(p []byte) (id uint16, name string, qtype, qclass uint16, qend int, ok bool) {
	if len(p) < 12 {
		return
	}
	flags := be.Uint16(p[2:])
	// a response, another opcode, or the C bit (a conflict notice, RFC 4795 section 4.1): not ours
	if flags&0x8000 != 0 || flags>>11&0xf != 0 || flags&0x0400 != 0 {
		return
	}
	if be.Uint16(p[4:]) != 1 || be.Uint16(p[6:]) != 0 || be.Uint16(p[8:]) != 0 {
		return
	}
	name, i, nok := dnsName(p, 12)
	if !nok || i+4 > len(p) {
		return
	}
	return be.Uint16(p), name, be.Uint16(p[i:]), be.Uint16(p[i+2:]), i + 4, true
}

// dnsName reads an uncompressed name at off; end is the byte after it.
func dnsName(p []byte, off int) (name string, end int, ok bool) {
	var labels []string
	i := off
	for {
		if i >= len(p) {
			return "", 0, false
		}
		l := int(p[i])
		i++
		if l == 0 {
			break
		}
		if l&0xc0 != 0 || i+l > len(p) {
			return "", 0, false
		}
		labels = append(labels, string(p[i:i+l]))
		i += l
	}
	return strings.Join(labels, "."), i, true
}

// llmnrAnswer is the response to the query q (parsed by parseLLMNRQuery) for a name that is
// ours: the addresses of the type asked; an empty answer for any other type of the name.
func llmnrAnswer(q []byte, qend int, qtype, qclass uint16, a Addrs) []byte {
	out := make([]byte, 12, 128)
	copy(out, q[:2])
	be.PutUint16(out[2:], 0x8000)
	be.PutUint16(out[4:], 1)
	out = append(out, q[12:qend]...)
	n := 0
	rr := func(t uint16, data []byte) {
		out = append(out, 0xc0, 0x0c) // the name of the question
		out = be.AppendUint16(out, t)
		out = be.AppendUint16(out, classIN)
		out = be.AppendUint32(out, llmnrTTL)
		out = be.AppendUint16(out, uint16(len(data)))
		out = append(out, data...)
		n++
	}
	if qclass == classIN {
		if qtype == typeA || qtype == typeANY {
			for _, p := range a.V4 {
				rr(typeA, p.Addr().AsSlice())
			}
		}
		if qtype == typeAAAA || qtype == typeANY {
			for _, x := range a.V6 {
				rr(typeAAAA, x.AsSlice())
			}
		}
	}
	be.PutUint16(out[6:], uint16(n))
	return out
}

// llmnrQuery asks for name's A record.
func llmnrQuery(id uint16, name string) []byte {
	out := make([]byte, 12, 40)
	be.PutUint16(out, id)
	be.PutUint16(out[4:], 1)
	out = append(out, byte(len(name)))
	out = append(out, name...)
	out = append(out, 0)
	out = be.AppendUint16(out, typeA)
	return be.AppendUint16(out, classIN)
}

// parseLLMNRResponse: a positive response and the name it is about.
func parseLLMNRResponse(p []byte) (id uint16, name string, ok bool) {
	if len(p) < 12 {
		return
	}
	flags := be.Uint16(p[2:])
	if flags&0x8000 == 0 || flags>>11&0xf != 0 || flags&0xf != 0 || be.Uint16(p[4:]) != 1 {
		return
	}
	name, _, ok = dnsName(p, 12)
	return be.Uint16(p), name, ok
}

// nbEncode is a NetBIOS name on the wire (RFC 1001 section 14.1): 15 characters padded with
// spaces and the suffix byte, each byte as two letters; no scope.
func nbEncode(name string, suffix byte) []byte {
	var raw [16]byte
	for i := range raw[:15] {
		raw[i] = ' '
	}
	copy(raw[:15], strings.ToUpper(name))
	raw[15] = suffix
	if name == "*" {
		raw = [16]byte{'*'}
	}
	out := make([]byte, 0, 34)
	out = append(out, 32)
	for _, c := range raw {
		out = append(out, 'A'+c>>4, 'A'+c&0xf)
	}
	return append(out, 0)
}

// nbDecode reads an encoded name at off: the name without padding, its suffix byte; "*" is the
// wildcard of a status query.
func nbDecode(p []byte, off int) (name string, suffix byte, end int, ok bool) {
	if off+34 > len(p) || p[off] != 32 || p[off+33] != 0 {
		return
	}
	var raw [16]byte
	for i := range raw {
		h, l := p[off+1+2*i]-'A', p[off+2+2*i]-'A'
		if h > 15 || l > 15 {
			return
		}
		raw[i] = h<<4 | l
	}
	if raw[0] == '*' {
		return "*", 0, off + 34, true
	}
	return strings.TrimRight(string(raw[:15]), " \x00"), raw[15], off + 34, true
}

// nbnsAnswer is the response to the NetBIOS name service packet p, or nil: a name query for one
// of names (the workstation <00> and the file server <20> names) gets the addresses, a status
// query (nbtstat -a) the list of names. Everything else (registrations, releases, other
// names) gets nothing.
func nbnsAnswer(p []byte, names []string, a Addrs) []byte {
	if len(p) < 12+34+4 || len(names) == 0 || len(a.V4) == 0 {
		return nil
	}
	flags := be.Uint16(p[2:])
	if flags&0x8000 != 0 || flags>>11&0xf != 0 || be.Uint16(p[4:]) != 1 {
		return nil
	}
	name, suffix, end, ok := nbDecode(p, 12)
	if !ok || end+4 > len(p) || be.Uint16(p[end+2:]) != classIN {
		return nil
	}
	mine := false
	for _, n := range names {
		mine = mine || strings.EqualFold(n, name)
	}
	out := make([]byte, 12, 300)
	copy(out, p[:2])
	be.PutUint16(out[6:], 1)
	out = append(out, p[12:end]...)
	switch be.Uint16(p[end:]) {
	case nbTypeNB:
		if !mine || (suffix != 0x00 && suffix != 0x20) {
			return nil
		}
		be.PutUint16(out[2:], 0x8500) // response, authoritative, recursion desired
		out = be.AppendUint16(out, nbTypeNB)
		out = be.AppendUint16(out, classIN)
		out = be.AppendUint32(out, nbTTL)
		out = be.AppendUint16(out, uint16(6*len(a.V4)))
		for _, x := range a.V4 {
			out = append(out, 0, 0) // a unique name of a B node
			out = append(out, x.Addr().AsSlice()...)
		}
	case nbTypeNBSTAT:
		if !mine && name != "*" {
			return nil
		}
		be.PutUint16(out[2:], 0x8400)
		out = be.AppendUint16(out, nbTypeNBSTAT)
		out = be.AppendUint16(out, classIN)
		out = be.AppendUint32(out, 0)
		out = be.AppendUint16(out, uint16(1+18*2*len(names)+46))
		out = append(out, byte(2*len(names)))
		for _, n := range names {
			for _, sfx := range []byte{0x00, 0x20} {
				out = append(out, nbEncodeRaw(n, sfx)...)
				out = append(out, 0x04, 0x00) // active, unique
			}
		}
		var stats [46]byte
		copy(stats[:6], a.MAC)
		out = append(out, stats[:]...)
	default:
		return nil
	}
	return out
}

// nbEncodeRaw is the 16 bytes of a name in a status response (not letter-encoded).
func nbEncodeRaw(name string, suffix byte) []byte {
	raw := []byte("               \x00")
	copy(raw[:15], strings.ToUpper(name))
	raw[15] = suffix
	return raw
}

// nbnsQuery asks the LAN (broadcast) who has name's file server name.
func nbnsQuery(id uint16, name string) []byte {
	out := make([]byte, 12, 50)
	be.PutUint16(out, id)
	be.PutUint16(out[2:], 0x0110) // recursion desired, broadcast
	be.PutUint16(out[4:], 1)
	out = append(out, nbEncode(name, 0x20)...)
	out = be.AppendUint16(out, nbTypeNB)
	return be.AppendUint16(out, classIN)
}

// parseNBNSResponse: a positive name query response and the name it is about.
func parseNBNSResponse(p []byte) (id uint16, name string, ok bool) {
	if len(p) < 12 {
		return
	}
	flags := be.Uint16(p[2:])
	if flags&0x8000 == 0 || flags>>11&0xf != 0 || flags&0xf != 0 || be.Uint16(p[6:]) == 0 {
		return
	}
	name, _, _, ok = nbDecode(p, 12)
	return be.Uint16(p), name, ok
}
