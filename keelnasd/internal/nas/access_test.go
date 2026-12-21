package nas

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"keelnas/internal/sys"
)

// TestAccessView: docs/16 section 3, points 1 to 7, on the fake: the kernel's answers come from
// a small NFSv4 evaluation of the fake's ACLs (fakeKernel), the reasons from the server's own.
func TestAccessView(t *testing.T) {
	s, w, call, _, home := datasetServer(t)
	fk := s.Sys.(*sys.Fake)
	s.syncJobs = true
	store := &aclStore{acl: map[string][]string{}}
	groups := map[string]PwGroup{"keelnas": {"keelnas", GroupID, nil}}
	w.mu.Lock()
	w.extra = func(line string, a []string) (string, error, bool) {
		switch {
		case line == "pw groupshow -a":
			var b strings.Builder
			for _, g := range groups {
				b.WriteString(g.Name + ":*:" + strconv.Itoa(g.GID) + ":" + strings.Join(g.Members, ",") + "\n")
			}
			return b.String(), nil, true
		case strings.HasPrefix(line, "pw group"):
			return "", nil, true
		}
		return "", nil, false
	}
	w.mu.Unlock()
	old := fk.Handle
	fk.Handle = func(line, stdin string) (string, error, bool) {
		if out, ok := store.handle(line); ok {
			return out, nil, true
		}
		return old(line, stdin)
	}
	call("POST", "/v1/users", `{"name":"carol","password":"c"}`)
	call("POST", "/v1/users", `{"name":"scan","password":"s"}`)
	call("POST", "/v1/users", `{"name":"eve","password":"e"}`)
	// keelAuth's dave is in team, and team in all: the sync unfolds it, dave is in both
	dave := SyncIDMin + 5
	s.mu.Lock()
	s.st.Directory = &Directory{Source: "auth1", Users: []DirUser{{Name: "dave", UID: dave, Enabled: true, HasPassword: true, Groups: []string{"team", "all"}}},
		Groups: []DirGroup{{Name: "team", GID: SyncIDMin + 10, Members: []string{"dave"}}, {Name: "all", GID: SyncIDMin + 11, Members: []string{"dave"}}}}
	s.mu.Unlock()
	w.mu.Lock()
	w.users["dave"] = PwUser{Name: "dave", UID: dave, GID: GroupID}
	w.mu.Unlock()
	groups["keelnas"] = PwGroup{"keelnas", GroupID, []string{"alice", "bob", "carol", "scan", "eve", "dave"}}
	w.mu.Lock()
	w.owners[home] = "2001:2000"
	w.mu.Unlock()
	groups["team"] = PwGroup{"team", SyncIDMin + 10, []string{"dave"}}
	groups["all"] = PwGroup{"all", SyncIDMin + 11, []string{"dave"}}

	if c, m := call("POST", "/v1/shares", `{"dataset":"tank/home","name":"cst","rw":["alice","bob"],"ro":["@all"]}`); c != 200 {
		t.Fatalf("share: %d %v", c, m)
	}
	for _, d := range []string{"共通/secret", "経理", "proj/a", "proj/b", "proj/c", "proj/a/deep"} {
		os.MkdirAll(filepath.Join(home, d), 0o770)
	}
	const (
		mod  = ":rwxpDdaARWc--s:"
		read = ":r-x---a-R-c--s:"
		full = ":rwxpDdaARWcCos:"
		none = ":--------------:"
	)
	down := func(p string) []string { return aclStrings(handedDown(parseACL(store.get(p)), true)) }
	if c, m := call("PUT", "/v1/shares/cst/folders/経理", `{"rw":["carol"]}`); c != 200 {
		t.Fatalf("経理 for carol: %d %v", c, m)
	}
	store.acl[filepath.Join(home, "共通")] = down(home)
	// a deny for alice set on 共通/secret in Windows, in front of what it inherits
	store.acl[filepath.Join(home, "共通/secret")] = append([]string{"user:alice" + full + "fd-----:deny"}, down(filepath.Join(home, "共通"))...)
	// proj: scan may only pass; below it a script wrote rw, ro and nothing
	store.acl[filepath.Join(home, "proj")] = append([]string{"user:scan" + read + "-------:allow"}, down(home)...)
	store.acl[filepath.Join(home, "proj/a")] = append([]string{"user:scan" + mod + "fd-----:allow"}, down(filepath.Join(home, "proj"))...)
	store.acl[filepath.Join(home, "proj/a/deep")] = down(filepath.Join(home, "proj/a"))
	store.acl[filepath.Join(home, "proj/b")] = append([]string{"user:scan" + read + "fd-----:allow"}, down(filepath.Join(home, "proj"))...)
	store.acl[filepath.Join(home, "proj/c")] = down(filepath.Join(home, "proj"))
	s.guestsTick() // scan is now in proj's list: let in at the root
	fk.Reset()

	accessProbe = fakeKernel(t, s, store, home)
	t.Cleanup(func() { accessProbe = accessProbeDefault })

	look := func(who, path string) AccessView {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"who": who, "path": path})
		c, m := call("POST", "/v1/shares/cst/access", string(b))
		if c != 200 {
			t.Fatalf("access of %s in %q: %d %v", who, path, c, m)
		}
		var v AccessView
		j, _ := json.Marshal(m)
		json.Unmarshal(j, &v)
		return v
	}
	kids := func(v AccessView) string {
		var o []string
		for _, e := range v.Children {
			x := e.Name + "=" + e.Access
			if e.Mixed {
				x += "*"
			}
			o = append(o, x)
		}
		return strings.Join(o, " ")
	}
	// 1. read-write on the share: read-write everywhere but where a deny says otherwise
	v := look("alice", "")
	if v.Self.Access != AccessRW || kids(v) != "proj=rw* 共通=rw* 経理=none" {
		t.Errorf("alice at the root: %s; %s", v.Self.Access, kids(v))
	}
	if y := v.Self.Why; y.Code != "entry" || y.Who != "alice" || y.Inherited {
		t.Errorf("alice's reason at the root: %+v", y)
	}
	// 4. the deny on 共通/secret; and what it inherits says where from
	v = look("alice", "共通")
	if v.Self.Access != AccessRW || kids(v) != "secret=deny" {
		t.Errorf("alice in 共通: %s; %s", v.Self.Access, kids(v))
	}
	if y := v.Self.Why; !y.Inherited || y.From == nil || *y.From != "" {
		t.Errorf("alice's reason in 共通: %+v", y)
	}
	if y := v.Children[0].Why; y.Code != "entry" || !y.Deny || y.Who != "alice" || y.Inherited {
		t.Errorf("the deny's reason: %+v", y)
	}
	if v := look("alice", "共通/secret"); v.Self.Access != AccessDeny {
		t.Errorf("alice in 共通/secret itself: %+v", v.Self)
	}
	// 2. only in a folder's list: pass the root, that folder read-write, the rest nothing
	v = look("carol", "")
	if v.Self.Access != AccessPass || kids(v) != "proj=none* 共通=none* 経理=rw" {
		t.Errorf("carol at the root: %s; %s", v.Self.Access, kids(v))
	}
	if v := look("carol", "共通"); v.Self.Access != AccessNone || v.Self.Why.Code != "no_entry" {
		t.Errorf("carol in 共通: %+v", v.Self)
	}
	// 3. proj passes; below it rw, ro and nothing, written on the folders themselves
	v = look("scan", "proj")
	if v.Self.Access != AccessPass || kids(v) != "a=rw b=ro c=none" {
		t.Errorf("scan in proj: %s; %s", v.Self.Access, kids(v))
	}
	if y := v.Children[1].Why; y.Code != "entry" || y.Who != "scan" || y.Inherited {
		t.Errorf("scan's reason in proj/b: %+v", y)
	}
	if v := look("scan", "proj/a/deep"); v.Self.Access != AccessRW || v.Self.Why.From == nil || *v.Self.Why.From != "proj/a" {
		t.Errorf("scan in proj/a/deep: %+v", v.Self)
	}
	// 5. groups in groups: via both, read-only through @all
	v = look("dave", "")
	if v.Self.Access != AccessRO || !slices.Equal(v.Via, []string{"all", "team"}) || v.Self.Why.Who != "@all" {
		t.Errorf("dave at the root: %+v via %v", v.Self, v.Via)
	}
	if v := look("@all", ""); v.Kind != "group" || v.Self.Access != AccessRO || kids(v) != "proj=ro* 共通=ro* 経理=none" {
		t.Errorf("@all at the root: %+v; %s", v.Self, kids(v))
	}
	// not in the share at all
	if v := look("eve", ""); v.Self.Access != AccessNone || v.Self.Why.Code != "not_in_share" || kids(v) != "proj=none 共通=none 経理=none" {
		t.Errorf("eve: %+v; %s", v.Self, kids(v))
	}
	// docs/16 section 7.5: the level without "different below", which comes from .../access/mixed
	// (the same answer as in one go); a change of a folder in keelNAS forgets what was found
	{
		b, _ := json.Marshal(map[string]any{"who": "alice", "path": "", "no_mixed": true})
		c, m := call("POST", "/v1/shares/cst/access", string(b))
		var v AccessView
		j, _ := json.Marshal(m)
		json.Unmarshal(j, &v)
		if c != 200 || kids(v) != "proj=rw 共通=rw 経理=none" {
			t.Errorf("no_mixed: %d %s", c, kids(v))
		}
		mixed := func(path string) string {
			t.Helper()
			c, m := call("POST", "/v1/shares/cst/access/mixed", `{"path":"`+path+`"}`)
			if c != 200 {
				t.Fatalf("mixed %q: %d %v", path, c, m)
			}
			j, _ := json.Marshal(m["mixed"])
			return string(j)
		}
		if g := mixed(""); g != `{"proj":true,"共通":true,"経理":false}` {
			t.Errorf("mixed at the root: %s", g)
		}
		if g := mixed("proj"); g != `{"a":false,"b":false,"c":false}` {
			t.Errorf("mixed in proj: %s", g)
		}
		if c, _ := call("POST", "/v1/shares/cst/access/mixed", `{"path":"nope"}`); c != 404 {
			t.Errorf("mixed of no folder: %d", c)
		}
		// a deny in 経理/x: still the old answer from the 5 minutes, until keelNAS changes a folder
		os.MkdirAll(filepath.Join(home, "経理/x"), 0o770)
		store.acl[filepath.Join(home, "経理/x")] = []string{"user:bob" + full + "fd-----:deny"}
		if g := mixed(""); g != `{"proj":true,"共通":true,"経理":false}` {
			t.Errorf("mixed kept: %s", g)
		}
		if c, m := call("PUT", "/v1/shares/cst/folders/経理", `{"rw":["carol"]}`); c != 200 {
			t.Fatalf("経理 again: %d %v", c, m)
		}
		if g := mixed(""); g != `{"proj":true,"共通":true,"経理":true}` {
			t.Errorf("mixed after a change: %s", g)
		}
		os.RemoveAll(filepath.Join(home, "経理/x"))
		delete(store.acl, filepath.Join(home, "経理/x"))
		s.hmu.Lock()
		s.mixedSeen = nil
		s.hmu.Unlock()
	}
	// docs/16 section 7.1: who gets in anywhere. team is in the list of no share, but its only
	// member is in through all (so it is looked at by the ACLs, not stopped at the list); eve is in nothing
	who := func() string {
		t.Helper()
		c, m := call("GET", "/v1/access/who", "")
		if c != 200 {
			t.Fatalf("who: %d %v", c, m)
		}
		var l AccessWhoList
		j, _ := json.Marshal(m)
		json.Unmarshal(j, &l)
		return strings.Join(l.In, " ")
	}
	if g := who(); g != "@all @team alice bob carol dave scan" {
		t.Errorf("who gets in: %q", g)
	}
	if v := look("@team", ""); v.Self.Why.Code == "not_in_share" {
		t.Errorf("@team, its members all in: %+v", v.Self)
	}
	// 7. disabled in keelAuth: nothing, and it says so; no apply needed
	s.mu.Lock()
	s.st.Directory.Users[0].Enabled = false
	s.mu.Unlock()
	if v := look("dave", ""); !v.Disabled || v.Self.Access != AccessNone || v.Self.Why.Code != "disabled" {
		t.Errorf("disabled dave: %+v", v)
	}
	// dave left out, and team with him (no enabled member left)
	if g := who(); g != "@all alice bob carol scan" {
		t.Errorf("who gets in, dave disabled: %q", g)
	}
	// a folder that is not there, a path out of the share, somebody unknown
	for _, b := range []string{`{"who":"alice","path":"nope"}`, `{"who":"alice","path":"../x"}`, `{"who":"nobody","path":""}`, `{"who":"alice","path":".zfs"}`} {
		if c, _ := call("POST", "/v1/shares/cst/access", b); c != 404 && c != 400 {
			t.Errorf("%s: %d", b, c)
		}
	}
	// it changed nothing
	if fk.Ran("setfacl") || fk.Ran("chmod") || fk.Ran("chown") {
		t.Errorf("looking changed something: %v", fk.Calls)
	}
}

var accessProbeDefault = accessProbe

// fakeKernel answers like access(2) over the fake's ACLs: every folder from the share's root
// down must give x; then r, w, x of the path itself, the first matching entry deciding.
func fakeKernel(t *testing.T, s *Server, store *aclStore, root string) func(int, int, []int, []string) ([]string, error) {
	return func(uid, gid int, gids []int, paths []string) ([]string, error) {
		pu, _ := s.pwUsers()
		pg, _ := s.pwGroups()
		name := ""
		for _, u := range pu {
			if u.UID == uid {
				name = u.Name
			}
		}
		var gnames []string
		for _, g := range pg {
			if slices.Contains(gids, g.GID) {
				gnames = append(gnames, g.Name)
			}
		}
		allows := func(p string, bit byte) bool {
			for _, l := range store.get(p) {
				a, _ := parseACE(l)
				if strings.Contains(a.flags, "i") || !strings.Contains(a.perm, string(bit)) {
					continue
				}
				who := strings.TrimPrefix(strings.TrimPrefix(a.who, "user:"), "group:")
				ok := a.who == "everyone@" || a.who == "group@" && slices.Contains(gnames, "keelnas") || a.who == "owner@" && name == "root" ||
					strings.HasPrefix(a.who, "user:") && who == name || strings.HasPrefix(a.who, "group:") && slices.Contains(gnames, who)
				if ok {
					return a.kind == "allow"
				}
			}
			return false
		}
		var out []string
		for _, p := range paths {
			rel, _ := filepath.Rel(root, p)
			cur, ok := root, true
			if rel != "." {
				for _, el := range strings.Split(rel, "/") {
					if !allows(cur, 'x') {
						ok = false
						break
					}
					cur = filepath.Join(cur, el)
				}
			}
			m := ""
			if ok {
				m = "e"
				for _, c := range []byte("rwx") {
					if allows(p, c) {
						m += string(c)
					}
				}
			}
			out = append(out, m)
		}
		return out, nil
	}
}

// TestAccessChild: the child's answers on real files, as whoever runs the test.
func TestAccessChild(t *testing.T) {
	d := t.TempDir()
	os.Mkdir(filepath.Join(d, "ro"), 0o555)
	os.Mkdir(filepath.Join(d, "shut"), 0o000)
	os.Mkdir(filepath.Join(d, "shut/in"), 0o777)
	os.Chmod(filepath.Join(d, "shut"), 0o000)
	t.Cleanup(func() { os.Chmod(filepath.Join(d, "shut"), 0o755) })
	var out bytes.Buffer
	in := strings.Join([]string{d, filepath.Join(d, "ro"), filepath.Join(d, "shut/in"), filepath.Join(d, "gone")}, "\x00") + "\x00"
	if err := AccessChild(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	want := "erwx\nerx\n\n\n"
	if os.Geteuid() == 0 {
		want = "erwx\nerwx\nerwx\n\n"
	}
	if out.String() != want {
		t.Errorf("child: %q, want %q", out.String(), want)
	}
}
