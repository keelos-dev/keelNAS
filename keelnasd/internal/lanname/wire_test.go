package lanname

import (
	"bytes"
	"net"
	"net/netip"
	"testing"
)

var testAddrs = Addrs{
	V4:  []netip.Prefix{netip.MustParsePrefix("192.0.2.20/24")},
	V6:  []netip.Addr{netip.MustParseAddr("fe80::1")},
	MAC: net.HardwareAddr{2, 0, 0, 0, 0, 1},
}

func TestLLMNR(t *testing.T) {
	q := llmnrQuery(0x1234, "testnas05")
	id, name, qt, qc, qend, ok := parseLLMNRQuery(q)
	if !ok || id != 0x1234 || name != "testnas05" || qt != typeA || qc != classIN || qend != len(q) {
		t.Fatalf("query: %v %x %q %d %d %d", ok, id, name, qt, qc, qend)
	}
	r := llmnrAnswer(q, qend, typeA, classIN, testAddrs)
	if rid, rname, ok := parseLLMNRResponse(r); !ok || rid != 0x1234 || rname != "testnas05" {
		t.Fatalf("response: %v %x %q", ok, rid, rname)
	}
	if be.Uint16(r[6:]) != 1 || !bytes.Equal(r[len(r)-4:], []byte{192, 0, 2, 20}) {
		t.Fatalf("A answer: % x", r)
	}
	r = llmnrAnswer(q, qend, typeAAAA, classIN, testAddrs)
	if be.Uint16(r[6:]) != 1 || len(r) != qend+12+16 || r[len(r)-1] != 1 {
		t.Fatalf("AAAA answer: % x", r)
	}
	if r = llmnrAnswer(q, qend, typeANY, classIN, testAddrs); be.Uint16(r[6:]) != 2 {
		t.Fatalf("ANY answer: % x", r)
	}
	if r = llmnrAnswer(q, qend, 16, classIN, testAddrs); be.Uint16(r[6:]) != 0 || len(r) != qend {
		t.Fatalf("TXT answer: % x", r)
	}
	// not queries of ours: a response, a conflict notice, a cut packet, a compressed name
	bad := [][]byte{r, q[:len(q)-1], q[:11]}
	c := bytes.Clone(q)
	c[2] |= 0x04
	bad = append(bad, c)
	c = bytes.Clone(q)
	c[12] = 0xc0
	bad = append(bad, c)
	for i, p := range bad {
		if _, _, _, _, _, ok := parseLLMNRQuery(p); ok {
			t.Errorf("bad packet %d parsed", i)
		}
	}
}

func TestNBNS(t *testing.T) {
	e := nbEncode("testnas05", 0x20)
	if len(e) != 34 || string(e[1:5]) != "FEEF" { // 'T' = 0x54, 'E' = 0x45
		t.Fatalf("encode: %q", e)
	}
	if n, s, end, ok := nbDecode(e, 0); !ok || n != "TESTNAS05" || s != 0x20 || end != 34 {
		t.Fatalf("decode: %v %q %x %d", ok, n, s, end)
	}
	names := []string{"TESTNAS05", "OTHER"}
	q := nbnsQuery(7, "TestNAS05")
	r := nbnsAnswer(q, names, testAddrs)
	if r == nil || be.Uint16(r[2:]) != 0x8500 || be.Uint16(r[4:]) != 0 || be.Uint16(r[6:]) != 1 ||
		!bytes.Equal(r[len(r)-6:], []byte{0, 0, 192, 0, 2, 20}) || len(r) != 12+34+10+6 {
		t.Fatalf("name answer: % x", r)
	}
	if id, n, ok := parseNBNSResponse(r); !ok || id != 7 || n != "TESTNAS05" {
		t.Fatalf("response: %v %d %q", ok, id, n)
	}
	if nbnsAnswer(nbnsQuery(7, "nobody"), names, testAddrs) != nil {
		t.Error("answered a name that is not ours")
	}
	if nbnsAnswer(q, nil, testAddrs) != nil || nbnsAnswer(r, names, testAddrs) != nil {
		t.Error("answered without names, or a response")
	}
	// the messenger name <03> is not ours
	q3 := bytes.Clone(q)
	copy(q3[12:], nbEncode("testnas05", 0x03))
	if nbnsAnswer(q3, names, testAddrs) != nil {
		t.Error("answered suffix 03")
	}
	// a registration (opcode 5) of our name gets nothing
	reg := bytes.Clone(q)
	reg[2] = 0x29
	if nbnsAnswer(reg, names, testAddrs) != nil {
		t.Error("answered a registration")
	}
	// nbtstat -a: the status of "*"
	st := bytes.Clone(q)
	copy(st[12:], nbEncode("*", 0))
	st[12+34+1] = nbTypeNBSTAT
	r = nbnsAnswer(st, names, testAddrs)
	want := 12 + 34 + 10 + 1 + 4*18 + 46
	if r == nil || len(r) != want || r[12+34+10] != 4 || string(r[12+34+11:12+34+11+15]) != "TESTNAS05      " ||
		!bytes.Equal(r[len(r)-46:len(r)-40], testAddrs.MAC) {
		t.Fatalf("status answer (%d bytes, want %d): % x", len(r), want, r)
	}
}

func TestSetNames(t *testing.T) {
	r := New(nil, func() string { return "" })
	r.SetNames([]string{"a", "b"})
	r.st["A"].Answering = true
	r.SetNames([]string{"b", "A", "c"})
	s := r.Status()
	if len(s) != 3 || s[0].Name != "B" || s[0].Answering || !s[1].Answering || s[2].Answering {
		t.Fatalf("status: %+v", s)
	}
	if n, _ := r.answering(); len(n) != 1 || n[0] != "A" {
		t.Fatalf("answering: %v", n)
	}
	r.SetNames(nil)
	if len(r.Status()) != 0 {
		t.Fatal("names left")
	}
}

func TestFromLAN(t *testing.T) {
	r := New(nil, nil)
	r.iface = "vtnet0"
	for a, want := range map[string]bool{
		"192.0.2.7": true, "192.0.2.20": false, "198.51.100.1": false,
		"fe80::2%vtnet0": true, "fe80::2%vtnet1": false, "fe80::1%vtnet0": false,
	} {
		if got := r.fromLAN(netip.MustParseAddr(a), testAddrs); got != want {
			t.Errorf("fromLAN(%s) = %v", a, got)
		}
	}
}
