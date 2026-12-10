package nas

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"keelnas/internal/sys"
)

// rvfs: the owners and ACLs of a real directory tree as the remap tests pretend them to be
// (a test cannot chown to other users): owners by relative path, ACLs by absolute path; a
// snapshot keeps a copy that a rollback brings back.
type rvfs struct {
	mu       sync.Mutex
	root     string
	own      map[string][2]int
	acl      map[string][]string
	savedOwn map[string][2]int
	savedACL map[string][]string
	chowns   map[string]int // this walk's lchowns per path
	nchown   int            // all lchowns (crashAt counts these)
	crashAt  int            // > 0: the walk "dies" (runtime.Goexit) at this lchown
	getfacls int
	setfacls int
	log      []string
}

const aclOwner = "owner@:rwxpDdaARWcCos:fd-----:allow"

func (v *rvfs) save() {
	v.savedOwn, v.savedACL = map[string][2]int{}, map[string][]string{}
	for k, x := range v.own {
		v.savedOwn[k] = x
	}
	for k, x := range v.acl {
		v.savedACL[k] = slices.Clone(x)
	}
	v.chowns = map[string]int{}
}

func (v *rvfs) restore() {
	v.own, v.acl = map[string][2]int{}, map[string][]string{}
	for k, x := range v.savedOwn {
		v.own[k] = x
	}
	for k, x := range v.savedACL {
		v.acl[k] = slices.Clone(x)
	}
	v.chowns = map[string]int{}
}

// remapTree builds the tree: two users' files that swap, a hard link, a symbolic link, a
// subdirectory of 300 files with ACL entries user:N / group:N, and .zfs, .keelnas (skipped).
func remapTreeBed(t *testing.T) *rvfs {
	root := t.TempDir()
	v := &rvfs{root: root, own: map[string][2]int{}, acl: map[string][]string{}, chowns: map[string]int{}}
	put := func(rel string, uid, gid int, acl ...string) {
		p := filepath.Join(root, rel)
		if rel != "." {
			if strings.HasSuffix(rel, "/") {
				os.MkdirAll(p, 0o755)
				rel = strings.TrimSuffix(rel, "/")
			} else {
				os.MkdirAll(filepath.Dir(p), 0o755)
				os.WriteFile(p, []byte("content of "+rel), 0o644)
			}
		}
		v.own[rel] = [2]int{uid, gid}
		v.acl[filepath.Join(root, rel)] = append([]string{aclOwner}, acl...)
	}
	put(".", 2001, 2000, "user:2001:rwxpDdaARWc--s:fd-----:allow", "user:2002:r-x---a-R-c--s:fd-----:allow")
	put("a.txt", 2001, 2000, "user:2001:rwxpDdaARWc--s:------I:allow", "user:2002:r-x---a-R-c--s:------I:allow")
	put("b.txt", 2002, 2001, "group:2001:rwxpDdaARWc--s:-------:allow")
	put("h1", 2001, 2000)
	os.Link(filepath.Join(root, "h1"), filepath.Join(root, "h2"))
	v.own["h2"] = v.own["h1"]
	os.Symlink("a.txt", filepath.Join(root, "link"))
	v.own["link"] = [2]int{2002, 2000}
	put("sub/", 2002, 2000, "user:2002:rwxpDdaARWc--s:fd----I:allow")
	for i := range 300 {
		switch i % 3 {
		case 0:
			put(fmt.Sprintf("sub/f%03d", i), 2001, 2000, "user:2001:rwxpDdaARWc--s:------I:allow", "user:2002:r-x---a-R-c--s:------I:allow")
		case 1:
			put(fmt.Sprintf("sub/f%03d", i), 2002, 2000, "user:2002:rwxpDdaARWc--s:------I:allow")
		default: // nobody mapped in its ACL, an owner that is not mapped
			put(fmt.Sprintf("sub/f%03d", i), 3000, 2000, "user:3000:rwxpDdaARWc--s:------I:allow")
		}
	}
	put(".zfs/", 2001, 2000)
	put(".zfs/x", 2001, 2000)
	put(".keelnas/", 2001, 2000)
	put(".keelnas/y", 2001, 2000)
	return v
}

// remapHooks puts the walk's chown and stat on the rvfs, and answers getfacl -n / setfacl
// for its paths, the target's mountpoint, the remap snapshot and its rollback.
func remapHooks(t *testing.T, v *rvfs, dz *mzfs, ds string) {
	oldS, oldL, oldO, oldB := remapStat, remapLchown, remapObjects, remapBatch
	t.Cleanup(func() { remapStat, remapLchown, remapObjects, remapBatch = oldS, oldL, oldO, oldB })
	remapBatch = 50
	remapObjects = func(string) int64 { return 400 }
	remapStat = func(e sys.TreeEntry) (int, int, uint64, uint64) {
		_, _, ino, nl := remapStatOS(e)
		v.mu.Lock()
		defer v.mu.Unlock()
		o := v.own[e.Rel]
		return o[0], o[1], ino, nl
	}
	remapLchown = func(_ *os.Root, rel string, uid, gid int) error {
		v.mu.Lock()
		v.own[rel] = [2]int{uid, gid}
		if rel == "h1" || rel == "h2" { // one inode
			v.own["h1"], v.own["h2"] = v.own[rel], v.own[rel]
		}
		v.chowns[rel]++
		v.nchown++
		if len(v.log) == 0 || v.log[len(v.log)-1] != "lchown" {
			v.log = append(v.log, "lchown")
		}
		crash := v.crashAt > 0 && v.nchown == v.crashAt
		v.mu.Unlock()
		if crash {
			runtime.Goexit() // keelnasd dies in the middle of the walk
		}
		return nil
	}
	old := dz.w.extra
	dz.w.extra = func(line string, a []string) (string, error, bool) {
		v.mu.Lock()
		defer v.mu.Unlock()
		switch {
		case line == "zfs get -H -o value mountpoint "+ds:
			return v.root + "\n", nil, true
		case strings.HasPrefix(line, "zfs snapshot "+ds+"@"+MovePrefix+"remap-"):
			_, n, _ := strings.Cut(a[2], "@")
			dz.addSnap(ds, n, "")
			v.save()
			v.log = append(v.log, "snapshot")
			return "", nil, true
		case strings.HasPrefix(line, "zfs rollback -r "+ds+"@"+MovePrefix+"remap-"):
			v.restore()
			v.log = append(v.log, "rollback")
			return "", nil, true
		case strings.HasPrefix(line, "getfacl -n "+v.root), strings.HasPrefix(line, "getfacl -q -n "+v.root):
			v.getfacls++
			var b strings.Builder
			quiet := a[1] == "-q"
			for _, p := range a[2:] {
				if quiet {
					p = a[len(a)-1]
				}
				if !quiet {
					fmt.Fprintf(&b, "# file: %s\n# owner: x\n# group: y\n", p)
				}
				for _, e := range v.acl[p] {
					fmt.Fprintf(&b, "            %s\n", e)
				}
				if quiet {
					break
				}
			}
			return b.String(), nil, true
		case strings.HasPrefix(line, "setfacl -a 0 "):
			i := 4
			for i+1 < len(a) && a[i] == "-x" {
				i += 2
			}
			if i >= len(a) || !strings.HasPrefix(a[i], v.root) {
				break
			}
			v.setfacls++
			for _, p := range a[i:] {
				v.acl[p] = strings.Split(a[3], ",")
			}
			return "", nil, true
		}
		v.mu.Unlock()
		out, err, ok := old(line, a)
		v.mu.Lock()
		return out, err, ok
	}
}

// remapped: what an owner pair or an ACL becomes under a map, applied once.
func remapPair(o [2]int, um, gm map[int]int) [2]int {
	if n, ok := um[o[0]]; ok {
		o[0] = n
	}
	if n, ok := gm[o[1]]; ok {
		o[1] = n
	}
	return o
}

// The plan: without remap the clashes refuse and say remap exists; with it, the map (a user
// of the same name keeps its number here, one not here gets a free number, identities left
// out), the datasets walked, and the note about the snapshots.
func TestMoveRemapPlan(t *testing.T) {
	_, sz, sts := moveSource(t)
	_, line := newToken(t, sts, `{"host":"127.0.0.1"}`)
	// here: bob is 2001, carol 2002; the source has alice 2001, bob 2002
	_, dz, dts, _ := moveTarget(t)
	fakeWire(t, sz, dz)
	for _, n := range []string{"bob", "carol"} {
		if c, m := do(t, dts, "POST", "/v1/users", `{"name":"`+n+`","password":"pw"}`); c != 200 {
			t.Fatal(c, m)
		}
	}
	items := `"items":[{"dataset":"tank/shares/docs"},{"dataset":"tank/luns/vol0"}]`
	p := planOf(t, dts, `{"token":"`+line+`",`+items+`}`)
	codes := []string{}
	for _, x := range p.Problems {
		codes = append(codes, x.Code)
		if !strings.Contains(x.Text, "remap") {
			t.Errorf("the refusal does not say remap exists: %s", x.Text)
		}
	}
	slices.Sort(codes)
	if p.OK || !p.RemapPossible || p.Remap != nil || fmt.Sprint(codes) != "[uid.id uid.name]" {
		t.Fatalf("without remap: ok %v possible %v %v %+v", p.OK, p.RemapPossible, codes, p.Remap)
	}
	if c, m := do(t, dts, "POST", "/v1/moves", `{"token":"`+line+`",`+items+`}`); c != 409 || !strings.Contains(m["error"].(string), "remap") {
		t.Errorf("start without remap %d %v", c, m)
	}
	p = planOf(t, dts, `{"token":"`+line+`","remap":true,`+items+`}`)
	if !p.OK || p.Remap == nil || p.RemapDatasets != 1 {
		t.Fatalf("with remap %+v", p)
	}
	// alice 2001 is bob's here: a new user with the next free number (2003); bob keeps 2001
	if fmt.Sprint(p.Remap.Users) != "[{bob 2002 2001 false} {alice 2001 2003 true}]" || len(p.Remap.Groups) != 0 {
		t.Errorf("map %+v", p.Remap)
	}
	if len(p.Users) != 1 || p.Users[0] != (User{Name: "alice", UID: 2003}) || fmt.Sprint(p.PasswordsNeeded) != "[alice]" {
		t.Errorf("users %+v %v", p.Users, p.PasswordsNeeded)
	}
	note := false
	for _, n := range p.Notes {
		note = note || n.Code == "note.remap" && n.Args[0] == "1"
	}
	if !note {
		t.Errorf("notes %+v", p.Notes)
	}
	// nothing clashes: remap asked for, nothing to do, nothing walked
	_, dz2, dts2, _ := moveTarget(t)
	fakeWire(t, sz, dz2)
	p = planOf(t, dts2, `{"token":"`+line+`","remap":true,`+items+`}`)
	if !p.OK || p.Remap == nil || len(p.Remap.Users) != 0 || p.RemapDatasets != 0 || p.RemapPossible {
		t.Errorf("no clash %+v", p)
	}
}

// movePeople directly: groups, the free-number choice, keelAuth's numbers never remapped.
func TestMoveRemapPeople(t *testing.T) {
	s, w, _, ts := newTestServer(t)
	z := newMZ(w)
	do(t, ts, "POST", "/v1/storage", `{"disks":["vtbd1"]}`)
	for _, n := range []string{"bob", "alice"} { // bob 2001, alice 2002
		do(t, ts, "POST", "/v1/users", `{"name":"`+n+`","password":"pw"}`)
	}
	w.mu.Lock()
	z.groups = "keelnas:*:2000:\nproj:*:2001:\nmedia:*:2002:\nkstaff:*:70000:\n"
	w.users["kay"] = PwUser{Name: "kay", UID: 70001, GID: GroupID} // a keelAuth user here
	w.mu.Unlock()
	in := &mvInfo{
		Users: []mvUser{{"alice", 2001, "local"}, {"bob", 2002, "local"}, {"dave", 2003, "local"}, {"erin", 2002 + 1000, "local"}},
		Groups: []mvGroup{{Name: "keelnas", GID: 2000, Kind: "local"}, {Name: "media", GID: 2001, Kind: "local"},
			{Name: "proj", GID: 2002, Kind: "local"}, {Name: "art", GID: 2002 + 1, Kind: "local"}, {Name: "film", GID: 2001 + 1000, Kind: "local"}},
	}
	plan := func(in *mvInfo, remap bool) *movePlan {
		p := &movePlan{Problems: []moveProblem{}}
		s.movePeople(in, p, remap, func(kind, item, code string, a ...any) {
			p.Problems = append(p.Problems, mkProblem(kind, item, mvMsg(code, a...)))
		})
		return p
	}
	p := plan(in, true)
	// the permutation alice/bob, dave and erin keep theirs (free here); groups: media/proj
	// swap, art keeps 2003, film keeps 3001
	if len(p.Problems) != 0 || fmt.Sprint(p.Remap.Users) != "[{alice 2001 2002 false} {bob 2002 2001 false}]" ||
		fmt.Sprint(p.Remap.Groups) != "[{media 2001 2002 false} {proj 2002 2001 false}]" {
		t.Errorf("permutation %+v %+v", p.Problems, p.Remap)
	}
	// a new group whose number is taken gets a free one that is neither here nor the source's
	in2 := &mvInfo{Groups: []mvGroup{{Name: "art", GID: 2001, Kind: "local"}, {Name: "x", GID: 2003, Kind: "local"}}}
	if p := plan(in2, true); fmt.Sprint(p.Remap.Groups) != "[{art 2001 2004 true}]" || fmt.Sprint(p.Groups) != "[{x 2003 local} {art 2004 local}]" {
		t.Errorf("free gid %+v %+v", p.Remap.Groups, p.Groups)
	}
	// keelAuth: a source keelAuth user whose number is somebody here, one whose name is here
	// with another number, a keelAuth group likewise: refused with remap too
	in3 := &mvInfo{Users: []mvUser{{"kim", 70001, "keelauth"}, {"kay", 70002, "keelauth"}},
		Groups: []mvGroup{{Name: "kstaff", GID: 70005, Kind: "keelauth"}, {Name: "kother", GID: 70000, Kind: "keelauth"}}}
	p = plan(in3, true)
	var codes []string
	for _, x := range p.Problems {
		codes = append(codes, x.Code)
	}
	if fmt.Sprint(codes) != "[uid.kaid uid.kaname gid.kaname gid.kaid]" || !p.Remap.empty() || p.RemapPossible {
		t.Errorf("keelAuth %v %+v possible %v", codes, p.Remap, p.RemapPossible)
	}
	// a local clash next to a keelAuth one: remap would not take everything away
	in4 := &mvInfo{Users: []mvUser{{"alice", 2001, "local"}, {"kim", 70001, "keelauth"}}}
	if p := plan(in4, false); p.RemapPossible || len(p.Problems) != 2 {
		t.Errorf("mixed %+v", p)
	}
}

func TestRemapACL(t *testing.T) {
	um, gm := map[int]int{2001: 2002, 2002: 2001}, map[int]int{2000: 2005}
	got, ok := remapACL([]string{"  owner@:rwx:fd-----:allow", "user:2001:rwx:------I:allow", "user:2002:r:------I:allow",
		"group:2000:r:-------:allow", "group:2001:r:-------:allow", "user:3000:r:-------:deny", "everyone@::-------:allow"}, um, gm)
	want := "owner@:rwx:fd-----:allow user:2002:rwx:------I:allow user:2001:r:------I:allow group:2005:r:-------:allow group:2001:r:-------:allow user:3000:r:-------:deny everyone@::-------:allow"
	if !ok || strings.Join(got, " ") != want {
		t.Errorf("%v %v", ok, got)
	}
	if _, ok := remapACL([]string{"owner@:rwx:fd-----:allow", "user:3000:r:-------:allow", "user:alice:r:-------:allow"}, um, gm); ok {
		t.Error("nothing mapped, but changed")
	}
}

// remapFlow: a source with alice 2001 / bob 2002, a target with bob 2001 / alice 2002 (the
// numbers swap), the share docs received with remap; the tree that stands for docs.
func remapFlow(t *testing.T) (*Server, *mzfs, string, *rvfs, func(string, string, string) (int, map[string]any), *sys.Fake) {
	_, sz, sts := moveSource(t)
	_, line := newToken(t, sts, `{"host":"127.0.0.1"}`)
	ds, dz, dts, df := moveTarget(t)
	fakeWire(t, sz, dz)
	for _, n := range []string{"bob", "alice"} {
		if c, m := do(t, dts, "POST", "/v1/users", `{"name":"`+n+`","password":"pw"}`); c != 200 {
			t.Fatal(c, m)
		}
	}
	v := remapTreeBed(t)
	remapHooks(t, v, dz, "tank/shares/docs")
	c, m := do(t, dts, "POST", "/v1/moves", `{"token":"`+line+`","remap":true,"items":[{"dataset":"tank/shares/docs","snapshots":"none"}]}`)
	if c != 200 || m["state"] != "received" {
		t.Fatalf("start %d %v", c, m)
	}
	id := m["id"].(string)
	if task := ds.mvGet(id); task.Remap == nil || fmt.Sprint(task.Remap.Users) != "[{alice 2001 2002 false} {bob 2002 2001 false}]" {
		t.Fatalf("task map %+v", task.Remap)
	}
	return ds, dz, id, v, func(method, path, body string) (int, map[string]any) { return do(t, dts, method, path, body) }, df
}

// remapCheck: every owner and ACL in the tree is the original one mapped exactly once; .zfs
// and .keelnas untouched; at most one lchown per path in the last walk, the hard link once.
func remapCheck(t *testing.T, v *rvfs, orig *rvfs) {
	t.Helper()
	um, gm := map[int]int{2001: 2002, 2002: 2001}, map[int]int{}
	v.mu.Lock()
	defer v.mu.Unlock()
	for rel, o := range orig.own {
		want := remapPair(o, um, gm)
		if strings.HasPrefix(rel, ".zfs") || strings.HasPrefix(rel, ".keelnas") {
			want = o
		}
		if v.own[rel] != want {
			t.Errorf("%s: owner %v, was %v, want %v", rel, v.own[rel], o, want)
		}
		if v.chowns[rel] > 1 {
			t.Errorf("%s: %d lchowns in one walk", rel, v.chowns[rel])
		}
	}
	if v.chowns["h1"]+v.chowns["h2"] != 1 || v.chowns["link"] != 1 {
		t.Errorf("hard link %d+%d, symbolic link %d lchowns", v.chowns["h1"], v.chowns["h2"], v.chowns["link"])
	}
	for p, acl := range orig.acl {
		want, _ := remapACL(acl, um, gm)
		if strings.Contains(p, "/.zfs") || strings.Contains(p, "/.keelnas") {
			want = acl
		}
		if strings.Join(v.acl[p], ",") != strings.Join(want, ",") {
			t.Errorf("%s: ACL %v, want %v", p, v.acl[p], want)
		}
	}
}

func copyVFS(v *rvfs) *rvfs {
	c := &rvfs{own: map[string][2]int{}, acl: map[string][]string{}}
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, x := range v.own {
		c.own[k] = x
	}
	for k, x := range v.acl {
		c.acl[k] = slices.Clone(x)
	}
	return c
}

// Finish with a map: the snapshot first, every owner and ACL entry mapped once (a
// permutation), getfacl in batches and setfacl only where something is mapped, the snapshot
// gone, then the shares; a second finish refused.
func TestMoveRemapFinish(t *testing.T) {
	ds, dz, id, v, call, _ := remapFlow(t)
	orig := copyVFS(v)
	c, m := call("POST", "/v1/moves/"+id+"/finish", ``)
	if c != 200 || m["state"] != "done" {
		t.Fatalf("finish %d %v", c, m)
	}
	remapCheck(t, v, orig)
	v.mu.Lock()
	logs, gets, sets := strings.Join(v.log, " "), v.getfacls, v.setfacls
	v.mu.Unlock()
	if logs != "snapshot lchown" {
		t.Errorf("order: %s", logs)
	}
	// 305 entries with an ACL (root, a, b, h1, sub, 300 files) in batches of 50: 7 getfacl;
	// setfacl only for the 4 kinds of ACL with a mapped number, per batch
	if gets != 7 || sets == 0 || sets > 7*4 {
		t.Errorf("getfacl %d, setfacl %d", gets, sets)
	}
	task := ds.mvGet(id)
	r := task.Items[0].Remap
	// walked: root, a, b, h1 (h2 is the same inode), link, sub, 300 files
	if r == nil || r.State != "done" || r.Files != 306 || r.Total != 400 || r.Owners != 1+1+1+1+1+1+200 || r.ACLs != 1+1+1+200 /* root, a, sub, 200 files: b names group 2001, not mapped */ || r.Redone != 0 {
		t.Errorf("item remap %+v", r)
	}
	dz.w.mu.Lock()
	for _, x := range dz.snaps["tank/shares/docs"] {
		if strings.HasPrefix(x.name, MovePrefix) {
			t.Errorf("snapshot left: %s", x.name)
		}
	}
	dz.w.mu.Unlock()
	st := ds.State()
	if sh := st.Share("docs"); sh == nil || fmt.Sprint(sh.RW, sh.RO) != "[alice] [bob]" {
		t.Errorf("share %+v", st.Shares)
	}
	if u := st.User("alice"); u == nil || u.UID != 2002 || st.User("bob").UID != 2001 || len(st.Users) != 2 {
		t.Errorf("users %+v", st.Users)
	}
	if c, _ := call("POST", "/v1/moves/"+id+"/finish", ``); c != 409 {
		t.Errorf("finish twice: %d", c)
	}
}

// keelnasd dies in the middle of the walk: the task file says remapping/walking; a new
// keelnasd rolls the dataset back to the remap snapshot and walks again from the start, so
// every entry ends up mapped exactly once. GET /v1/jobs shows the phase meanwhile.
func TestMoveRemapRestart(t *testing.T) {
	ds, _, id, v, call, df := remapFlow(t)
	orig := copyVFS(v)
	v.mu.Lock()
	v.crashAt = 120
	v.mu.Unlock()
	c, m := call("POST", "/v1/moves/"+id+"/finish", ``)
	if c != 200 || m["state"] != "running" || m["phase"] != "remapping" {
		t.Fatalf("finish %d %v", c, m)
	}
	ds.mv.mu.Lock()
	ds.mv.loaded = false // read the file as a new keelnasd would
	ds.mv.mu.Unlock()
	if task := ds.mvGet(id); task == nil || task.State != "running" || task.Items[0].Remap.State != "walking" {
		t.Fatalf("after the crash %+v", task)
	}
	v.mu.Lock()
	half := 0
	for rel, o := range orig.own {
		if v.own[rel] != o {
			half++
		}
	}
	v.crashAt = 0
	v.mu.Unlock()
	if half == 0 {
		t.Fatal("the walk changed nothing before it died")
	}
	jobs := ds.moveJobs()
	if len(jobs) != 1 || jobs[0].Phase != "remapping" || jobs[0].Total != 400 || jobs[0].State != "running" {
		t.Errorf("jobs %+v", jobs)
	}
	s2, err := NewServer(df, StatePath, "test", log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	s2.syncJobs = true
	s2.MoveResume()
	task := s2.mvGet(id)
	if task == nil || task.State != "done" || task.Items[0].Remap.State != "done" || task.Items[0].Remap.Redone != 1 {
		t.Fatalf("after the restart %+v", task)
	}
	v.mu.Lock()
	logs := strings.Join(v.log, " ")
	v.mu.Unlock()
	if logs != "snapshot lchown rollback lchown" {
		t.Errorf("order: %s", logs)
	}
	remapCheck(t, v, orig)
	if sh := s2.State().Share("docs"); sh == nil {
		t.Error("no share after the restart")
	}
}

// A walk that fails (an entry cannot be changed) fails the task in its phase; continue
// rolls back and walks again.
func TestMoveRemapFailContinue(t *testing.T) {
	ds, _, id, v, call, _ := remapFlow(t)
	orig := copyVFS(v)
	old := remapLchown
	n := 0
	remapLchown = func(r *os.Root, rel string, uid, gid int) error {
		if n++; n == 50 {
			return fmt.Errorf("lchown %s: read-only file system", rel)
		}
		return old(r, rel, uid, gid)
	}
	c, m := call("POST", "/v1/moves/"+id+"/finish", ``)
	if c != 200 || m["state"] != "failed" || m["phase"] != "remapping" || m["error_msg"].(map[string]any)["code"] != "remap.entries" {
		t.Fatalf("finish %d %v", c, m)
	}
	if st := ds.State(); len(st.Shares) != 0 {
		t.Errorf("shares live after a failed remap: %+v", st.Shares)
	}
	remapLchown = old
	if c, m := call("POST", "/v1/moves/"+id+"/start", ``); c != 200 || m["state"] != "done" {
		t.Fatalf("continue %d %v", c, m)
	}
	remapCheck(t, v, orig)
	if r := ds.mvGet(id).Items[0].Remap; r.Redone != 1 {
		t.Errorf("redone %d", r.Redone)
	}
}
