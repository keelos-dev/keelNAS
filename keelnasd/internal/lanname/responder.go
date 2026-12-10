package lanname

import (
	"crypto/rand"
	"log"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Conflict: another machine on the LAN answers the name.
type Conflict struct {
	Address string `json:"address"`
	Via     string `json:"via"` // "llmnr" or "netbios"
}

// NameStatus is one name as the responder has it now.
type NameStatus struct {
	Name      string    `json:"name"`
	Answering bool      `json:"answering"`
	Conflict  *Conflict `json:"conflict,omitempty"`
}

// Responder answers the names on one interface. A name is answered only after the LAN was asked
// and nobody else had it (RFC 4795 section 4), and the LAN is asked again every CheckEvery: a name
// somebody else holds is taken up once he is gone, and one that somebody else begins to answer
// too is reported. When two answer the same name, the one with the lower IPv4 address goes on
// and the other stops, so two of us never both stop and both start again.
type Responder struct {
	Log *log.Logger
	// Iface names the LAN interface now ("" = none yet); asked at every round.
	Iface func() string

	mu    sync.Mutex
	names []string // upper case
	st    map[string]*NameStatus
	addrs Addrs
	iface string
	kick  chan struct{}
}

// CheckEvery is the time between two uniqueness checks.
const CheckEvery = 30 * time.Second

func New(lg *log.Logger, iface func() string) *Responder {
	return &Responder{Log: lg, Iface: iface, st: map[string]*NameStatus{}, kick: make(chan struct{}, 1)}
}

// SetNames replaces the names. Names that stay keep their state; a new one is answered after
// its first check, a removed one is not answered from now on.
func (r *Responder) SetNames(names []string) {
	var up []string
	for _, n := range names {
		up = append(up, strings.ToUpper(n))
	}
	r.mu.Lock()
	changed := !slices.Equal(up, r.names)
	if changed {
		st := map[string]*NameStatus{}
		for _, n := range up {
			if old := r.st[n]; old != nil {
				st[n] = old
			} else {
				st[n] = &NameStatus{Name: n}
			}
		}
		r.names, r.st = up, st
	}
	r.mu.Unlock()
	if changed {
		select {
		case r.kick <- struct{}{}:
		default:
		}
	}
}

// Status is every name with its state, in the order they were set.
func (r *Responder) Status() []NameStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []NameStatus{}
	for _, n := range r.names {
		s := *r.st[n]
		if s.Conflict != nil {
			c := *s.Conflict
			s.Conflict = &c
		}
		out = append(out, s)
	}
	return out
}

// answering: the names answered now, and the interface's addresses.
func (r *Responder) answering() ([]string, Addrs) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, n := range r.names {
		if r.st[n].Answering {
			out = append(out, n)
		}
	}
	return out, r.addrs
}

type sockets struct {
	conns []*net.UDPConn
	key   string
}

func (s *sockets) close() {
	for _, c := range s.conns {
		c.Close()
	}
}

// Run does the work; it does not return. Without names no socket is open.
func (r *Responder) Run() {
	var socks *sockets
	lastErr := ""
	for {
		r.mu.Lock()
		names := slices.Clone(r.names)
		r.mu.Unlock()
		iface := ""
		if len(names) > 0 {
			iface = r.Iface()
		}
		var ifi *net.Interface
		var a Addrs
		if iface != "" {
			ifi, a = readIface(iface)
		}
		want := ifi != nil && len(a.V4) > 0
		key := iface + " " + addrsKey(a)
		if socks != nil && (!want || socks.key != key) {
			socks.close() // the interface or its addresses changed: join again
			socks = nil
		}
		r.mu.Lock()
		if r.iface != iface { // another interface is another LAN: every name is checked anew
			for _, s := range r.st {
				s.Answering, s.Conflict = false, nil
			}
			r.iface = iface
		}
		r.addrs = a
		r.mu.Unlock()
		if want && socks == nil {
			var err error
			if socks, err = r.open(ifi, a); err != nil {
				if err.Error() != lastErr {
					r.Log.Printf("names on %s: %v (trying again)", iface, err)
				}
				lastErr = err.Error()
			} else {
				lastErr = ""
				socks.key = key
			}
		}
		wait := CheckEvery
		if socks != nil {
			r.check(a, names)
		} else if len(names) > 0 {
			wait = 5 * time.Second // the address may come from DHCP a little later
		}
		select {
		case <-r.kick:
		case <-time.After(wait):
		}
	}
}

func addrsKey(a Addrs) string {
	var b strings.Builder
	for _, p := range a.V4 {
		b.WriteString(p.String() + " ")
	}
	for _, x := range a.V6 {
		b.WriteString(x.String() + " ")
	}
	return b.String()
}

// readIface: the interface and its addresses; nil when it is not there.
func readIface(name string) (*net.Interface, Addrs) {
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		return nil, Addrs{}
	}
	a := Addrs{MAC: ifi.HardwareAddr}
	as, _ := ifi.Addrs()
	for _, x := range as {
		n, ok := x.(*net.IPNet)
		if !ok {
			continue
		}
		ones, _ := n.Mask.Size()
		if ip4 := n.IP.To4(); ip4 != nil {
			ad, _ := netip.AddrFromSlice(ip4)
			a.V4 = append(a.V4, netip.PrefixFrom(ad, ones))
		} else if ad, ok := netip.AddrFromSlice(n.IP); ok {
			a.V6 = append(a.V6, ad)
		}
	}
	return ifi, a
}

func (r *Responder) open(ifi *net.Interface, a Addrs) (*sockets, error) {
	s := &sockets{}
	ll4, err := net.ListenMulticastUDP("udp4", ifi, &net.UDPAddr{IP: net.IPv4(224, 0, 0, 252), Port: llmnrPort})
	if err != nil {
		return nil, err
	}
	s.conns = append(s.conns, ll4)
	nb, err := net.ListenUDP("udp4", &net.UDPAddr{Port: nbnsPort})
	if err != nil {
		s.close()
		return nil, err
	}
	s.conns = append(s.conns, nb)
	go r.serve(ll4, false)
	go r.serve(nb, true)
	if len(a.V6) > 0 {
		// IPv6 is extra: without it the names are still found over IPv4
		ll6, err := net.ListenMulticastUDP("udp6", ifi, &net.UDPAddr{IP: net.ParseIP("ff02::1:3"), Port: llmnrPort})
		if err != nil {
			r.Log.Printf("names on %s: LLMNR over IPv6: %v", ifi.Name, err)
		} else {
			s.conns = append(s.conns, ll6)
			go r.serve(ll6, false)
		}
	}
	r.Log.Printf("names on %s: listening (LLMNR, NetBIOS name service)", ifi.Name)
	return s, nil
}

// serve answers on one socket until it is closed.
func (r *Responder) serve(c *net.UDPConn, netbios bool) {
	buf := make([]byte, 1500)
	for {
		n, src, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		names, a := r.answering()
		if len(names) == 0 || !r.fromLAN(src.Addr(), a) {
			continue
		}
		var out []byte
		if netbios {
			out = nbnsAnswer(buf[:n], names, a)
		} else if _, name, qt, qc, qend, ok := parseLLMNRQuery(buf[:n]); ok {
			for _, x := range names {
				if strings.EqualFold(x, name) {
					out = llmnrAnswer(buf[:n], qend, qt, qc, a)
				}
			}
		}
		if out != nil {
			c.WriteToUDPAddrPort(out, src)
		}
	}
}

// fromLAN: the sender is another machine on the LAN interface's own networks. Queries from
// elsewhere (the links to the host, a routed network) get no answer: these are link-local protocols.
func (r *Responder) fromLAN(src netip.Addr, a Addrs) bool {
	r.mu.Lock()
	iface := r.iface
	r.mu.Unlock()
	src = src.Unmap()
	if src.Is4() {
		for _, p := range a.V4 {
			if p.Addr() == src {
				return false // our own check
			}
		}
		for _, p := range a.V4 {
			if p.Contains(src) {
				return true
			}
		}
		return false
	}
	if z := src.Zone(); z != "" && z != iface {
		return false
	}
	return !slices.Contains(a.V6, src.WithZone(""))
}

// check asks the LAN for every name (LLMNR to the group, NetBIOS to the broadcast address,
// twice) and sets each name's state from who answered.
func (r *Responder) check(a Addrs, names []string) {
	own := a.V4[0].Addr()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: own.AsSlice()})
	if err != nil {
		r.Log.Printf("names: check: %v", err)
		return
	}
	defer c.Close()
	if rc, err := c.SyscallConn(); err == nil {
		rc.Control(func(fd uintptr) { // the group is asked on the LAN interface, whatever the routes say
			syscall.SetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, own.As4())
		})
	}
	var rnd [2]byte
	rand.Read(rnd[:])
	base := be.Uint16(rnd[:])
	found := map[string]Conflict{}
	buf := make([]byte, 1500)
	for round := 0; round < 2; round++ {
		for i, n := range names {
			id := base + uint16(i)
			c.WriteToUDP(llmnrQuery(id, n), &net.UDPAddr{IP: net.IPv4(224, 0, 0, 252), Port: llmnrPort})
			for _, p := range a.V4 {
				if p.Bits() > 30 {
					continue
				}
				bc := p.Addr().As4()
				m := net.CIDRMask(p.Bits(), 32)
				for k := range bc {
					bc[k] |= ^m[k]
				}
				c.WriteToUDP(nbnsQuery(id, n), &net.UDPAddr{IP: bc[:], Port: nbnsPort})
			}
		}
		c.SetReadDeadline(time.Now().Add(600 * time.Millisecond))
		for {
			n, src, err := c.ReadFromUDPAddrPort(buf)
			if err != nil {
				break
			}
			from := src.Addr().Unmap()
			if slices.ContainsFunc(a.V4, func(p netip.Prefix) bool { return p.Addr() == from }) {
				continue
			}
			var id uint16
			var name, via string
			var ok bool
			switch src.Port() {
			case llmnrPort:
				id, name, ok = parseLLMNRResponse(buf[:n])
				via = "llmnr"
			case nbnsPort:
				id, name, ok = parseNBNSResponse(buf[:n])
				via = "netbios"
			}
			k := int(id - base)
			if ok && k < len(names) && strings.EqualFold(names[k], name) {
				if _, have := found[names[k]]; !have {
					found[names[k]] = Conflict{Address: from.String(), Via: via}
				}
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, n := range names {
		s := r.st[n]
		if s == nil {
			continue // removed meanwhile
		}
		cf, hit := found[n]
		switch {
		case !hit:
			if !s.Answering {
				r.Log.Printf("names: answering %s", n)
			}
			s.Answering, s.Conflict = true, nil
		default:
			if s.Conflict == nil || s.Conflict.Address != cf.Address {
				r.Log.Printf("names: %s is also answered by %s (%s)", n, cf.Address, cf.Via)
			}
			other, _ := netip.ParseAddr(cf.Address)
			if s.Answering && !own.Less(other) {
				r.Log.Printf("names: no longer answering %s", n)
				s.Answering = false
			}
			s.Conflict = &cf
		}
	}
}
