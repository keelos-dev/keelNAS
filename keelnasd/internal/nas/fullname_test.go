package nas

import (
	"strings"
	"testing"
)

func TestFullName(t *testing.T) {
	for _, c := range []struct{ display, want string }{
		{"山田　太郎", "山田　太郎"},
		{"Yamada, Taro (営業)", "Yamada, Taro (営業)"},
		{"  a:b\n c\x00 ", "a b c"},
		{"", "taroy"},
		{" \t:", "taroy"},
		{"bad\xffbyte", "badbyte"},
		{strings.Repeat("長", 150), strings.Repeat("長", 100)},
	} {
		if got := FullName("taroy", c.display); got != c.want {
			t.Errorf("FullName(%q) = %q, want %q", c.display, got, c.want)
		}
	}
	m := ParsePdbNames("old1:2001:keelNAS user\ntaroy:2002:山田　太郎\nx:2003:\nbad line\n")
	if len(m) != 3 || m["old1"] != "keelNAS user" || m["taroy"] != "山田　太郎" || m["x"] != "" {
		t.Errorf("ParsePdbNames: %v", m)
	}
}

// Full names in the system accounts and in Samba's (docs/14). The fake Samba behaves as the
// real one was seen to: an account takes the gecos when it is made or imported, and keeps it.
func TestFullNames(t *testing.T) {
	s, w, f, _, call := newDirServer(t)
	names := map[string]string{} // Samba's full names
	inner := w.extra
	w.extra = func(line string, a []string) (string, error, bool) {
		switch {
		case strings.HasPrefix(line, "pw usermod -n ") && a[4] == "-c":
			u := w.users[a[3]]
			u.Gecos = strings.SplitN(line, " -c ", 2)[1]
			w.users[a[3]] = u
			return "", nil, true
		case line == "pdbedit -s "+SmbConf+" -L":
			var b strings.Builder
			for n, full := range names {
				b.WriteString(n + ":1:" + full + "\n")
			}
			return b.String(), nil, true
		case strings.HasPrefix(line, "pdbedit -s "+SmbConf+" -u "):
			names[a[4]] = strings.SplitN(line, " -f ", 2)[1]
			return "", nil, true
		case line == "pdbedit -s "+SmbConf+" -i smbpasswd:"+syncPDB:
			for n := range ParsePdb(string(f.Files[syncPDB])) {
				names[n] = w.users[n].Gecos
			}
		case strings.HasPrefix(line, "smbpasswd"):
			if n := a[len(a)-1]; names[n] == "" {
				names[n] = w.users[n].Gecos
			}
		}
		return inner(line, a)
	}
	dn := func(name, display string) string {
		return strings.Replace(user(name, map[string]int{"taroy": 70001, "hanakos": 70002, "nodn": 70003}[name], true, hashA),
			`"display_name":"`+strings.ToUpper(name[:1])+name[1:]+`"`, `"display_name":"`+display+`"`, 1)
	}
	call("POST", "/v1/storage", `{"disks":["vtbd1"]}`)
	if c, m := call("POST", "/v1/users", `{"name":"eve","password":"pw"}`); c != 200 {
		t.Fatalf("local user %d %v", c, m)
	}
	if c, m := call("PUT", "/v1/directory", syncBody(1, dn("taroy", "山田　太郎")+","+dn("hanakos", "佐藤: 花子")+","+dn("nodn", ""), "")); c != 200 || m["ok"] != true {
		t.Fatalf("sync %d %v", c, m)
	}
	check := func(when string, want map[string]string) {
		t.Helper()
		for n, full := range want {
			if w.users[n].Gecos != full || names[n] != full {
				t.Errorf("%s: %s is %q in the system and %q in Samba, want %q", when, n, w.users[n].Gecos, names[n], full)
			}
		}
	}
	check("first sync", map[string]string{"eve": "eve", "taroy": "山田　太郎", "hanakos": "佐藤  花子", "nodn": "nodn"})

	// keelAuth changes a display name: both follow, nothing else is touched
	f.Reset()
	if c, m := call("PUT", "/v1/directory", syncBody(2, dn("taroy", "山田　次郎")+","+dn("hanakos", "佐藤: 花子")+","+dn("nodn", ""), "")); c != 200 || m["ok"] != true {
		t.Fatalf("sync 2 %d %v", c, m)
	}
	check("renamed", map[string]string{"eve": "eve", "taroy": "山田　次郎", "hanakos": "佐藤  花子", "nodn": "nodn"})
	for _, c := range f.Calls {
		if (strings.Contains(c, " -c ") || strings.Contains(c, " -f ")) && !strings.Contains(c, "taroy") {
			t.Errorf("an account that did not change was written: %s", c)
		}
	}

	// accounts from before: "keelNAS user" everywhere; the next apply puts them right
	for n, u := range w.users {
		if u.GID == GroupID {
			u.Gecos = "keelNAS user"
			w.users[n] = u
			names[n] = "keelNAS user"
		}
	}
	s.mu.Lock()
	s.applyLocked()
	s.mu.Unlock()
	check("after an upgrade", map[string]string{"eve": "eve", "taroy": "山田　次郎", "hanakos": "佐藤  花子", "nodn": "nodn"})
}
