package nas

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"keelnas/internal/lanname"
)

// The names keelNAS answers on the LAN (docs/11): computers there find it as \\NAME without a
// DNS server; a keelNAS that replaces an old file server answers the old server's name, and the
// paths written into scanners, shortcuts and scripts go on working. state.json's "names"; none =
// no name is answered and no port is open (as before docs/11). The answering itself is
// internal/lanname. Samba's own "netbios name" stays what it is: a standalone Samba keeps its
// machine SID under that name, so changing it would give every user and group a new SID.

// MaxNames is how many names one keelNAS may answer.
const MaxNames = 8

var lanNameRE = regexp.MustCompile(`^[A-Z0-9]([A-Z0-9-]{0,13}[A-Z0-9])?$`)

// ValidNames checks names by the NetBIOS rules (at most 15 letters, digits and hyphens, no
// hyphen at either end, not digits only) and returns them in upper case.
func ValidNames(in []string) ([]string, error) {
	out := []string{}
	for _, n := range in {
		n = strings.ToUpper(strings.TrimSpace(n))
		if !lanNameRE.MatchString(n) || strings.Trim(n, "0123456789") == "" {
			return nil, fmt.Errorf("name %q: 1 to 15 letters, digits and hyphens, with at least one letter and no hyphen at either end", n)
		}
		if slices.Contains(out, n) {
			return nil, fmt.Errorf("name %s is there twice", n)
		}
		out = append(out, n)
	}
	if len(out) > MaxNames {
		return nil, fmt.Errorf("at most %d names", MaxNames)
	}
	return out, nil
}

// lanIface is the LAN interface's name for the responder ("" = none).
func (s *Server) lanIface() string {
	if i := lan(s.ifaces()); i != nil {
		return i.Name
	}
	return ""
}

// putNames is PUT /v1/network/names {"names":[...]}; an empty list answers no name.
func (s *Server) putNames(r *http.Request) (any, error) {
	var b struct {
		Names []string `json:"names"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	names, err := ValidNames(b.Names)
	if err != nil {
		return nil, bad("%v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st.Clone()
	st.Names = names
	if err := SaveState(s.Sys, s.StatePath, st); err != nil {
		return nil, err
	}
	s.st = st
	s.names.SetNames(names)
	s.Log.Printf("names on the LAN: %v", names)
	return map[string]any{"ok": true, "names": names}, nil
}

// nameAlerts: a name somebody else on the LAN answers too.
func nameAlerts(st []lanname.NameStatus) []Alert {
	var a []Alert
	for _, n := range st {
		if n.Conflict == nil {
			continue
		}
		txt := fmt.Sprintf("Another machine (%s) answers the name %s on the LAN", n.Conflict.Address, n.Name)
		if !n.Answering {
			txt += "; keelNAS does not answer it until that machine stops"
		}
		a = append(a, Alert{Level: "warning", Code: "name_conflict", Object: n.Name + " (" + n.Conflict.Address + ")", Text: txt + "."})
	}
	return a
}
