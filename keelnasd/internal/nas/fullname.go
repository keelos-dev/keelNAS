package nas

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Full names (docs/14). Windows shows an account as "full name (SERVER\account)" in a file's
// security tab and in its "select users" dialog. The full name of a keelAuth user is keelAuth's
// display name; without one, and for keelNAS's own users, it is the account name. It is in two
// places: the system account's gecos field, and Samba's account (passdb.tdb), which takes the
// gecos once, when the account is made or imported, and keeps its own copy from then on.

// maxFullName is in characters; longer display names are cut.
const maxFullName = 100

// FullName is what a display name becomes as an account's full name: no control characters and
// no ':' (passwd's field separator: pw refuses it), spaces at the ends removed. Nothing left = the account name.
func FullName(account, display string) string {
	var b strings.Builder
	n := 0
	for _, r := range display {
		switch {
		case r == utf8.RuneError || unicode.IsControl(r):
			continue
		case r == ':':
			r = ' '
		}
		if n == maxFullName {
			break
		}
		b.WriteRune(r)
		n++
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		return s
	}
	return account
}

// fullNames is the full name of every account of the state.
func (st *State) fullNames() map[string]string {
	m := map[string]string{}
	for _, u := range st.Users {
		m[u.Name] = u.Name
	}
	if st.Directory != nil {
		for _, u := range st.Directory.Users {
			if u.Problem == "" {
				m[u.Name] = FullName(u.Name, u.DisplayName)
			}
		}
	}
	return m
}

// ParsePdbNames reads `pdbedit -L`: account:uid:full name.
func ParsePdbNames(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(strings.TrimRight(line, "\r"), ":", 3)
		if len(f) == 3 && f[0] != "" {
			m[f[0]] = f[2]
		}
	}
	return m
}

// sambaFullNames sets the full name of the Samba accounts that have another one. After every
// step that makes Samba accounts (a password, a sync with keelAuth, restored passwords) and in
// apply (accounts from before docs/14 say "keelNAS user"). Called with mu held.
func (s *Server) sambaFullNames(st *State) {
	out, err := s.Sys.Run("", "pdbedit", "-s", SmbConf, "-L")
	if err != nil {
		return // no database yet
	}
	have := ParsePdbNames(out)
	want := st.fullNames()
	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	for _, name := range sorted(names) {
		if cur, ok := have[name]; ok && cur != want[name] {
			if _, err := s.run("", "pdbedit", "-s", SmbConf, "-u", name, "-f", want[name]); err != nil {
				s.Log.Printf("full name of %s: %v", name, err)
			}
		}
	}
}
