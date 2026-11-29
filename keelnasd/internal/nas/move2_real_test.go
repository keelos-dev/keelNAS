package nas

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"keelnas/internal/sys"
)

// TestRealMovePick is mode 2 with real ZFS and the system's tar (FreeBSD only;
// KEELNAS_REAL_MOVE=SRCPOOL,DSTPOOL, both empty pools that may be written to). The source
// dataset has atime=on. Part of a tree is picked and moved, the first stream cut after
// 300 KiB and resumed from the list (the source must be asked only for what is missing or
// half-written); then on the source: add, modify, delete, rename, chmod only, a file only
// read, a directory moved out and one moved in; changes must sort them into the four classes,
// a rerun must make the target the same as the source again (contents, modes, flags, ACL)
// after a snapshot of the target. No apply: neither side's settings are committed.
func TestRealMovePick(t *testing.T) {
	pools := strings.Split(os.Getenv("KEELNAS_REAL_MOVE"), ",")
	if len(pools) != 2 || pools[0] == "" || pools[1] == "" {
		t.Skip("KEELNAS_REAL_MOVE=SRCPOOL,DSTPOOL not set")
	}
	sp, dp := pools[0], pools[1]
	lg := log.New(os.Stderr, "", log.LstdFlags)
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := sys.Real{}.Run("", name, args...)
		if err != nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return out
	}
	// the pools are fresh: leave nothing behind, held snapshots included
	t.Cleanup(func() {
		for _, d := range []string{sp + "/shares", dp + "/shares"} {
			out, _ := sys.Real{}.Run("", "zfs", "list", "-H", "-o", "name", "-t", "snapshot", "-r", d)
			for _, sn := range strings.Fields(out) {
				sys.Real{}.Run("", "zfs", "release", moveHoldTag, sn)
			}
			sys.Real{}.Run("", "zfs", "destroy", "-R", "-f", d)
		}
	})
	smp, dmp := t.TempDir(), t.TempDir()
	run("zfs", "create", "-o", "canmount=off", sp+"/shares")
	run("zfs", "create", "-o", "canmount=off", dp+"/shares")
	// create with a mountpoint mounts it; unmounted again before TempDir's removal
	run("zfs", "create", "-o", "atime=on", "-o", "mountpoint="+smp, sp+"/shares/pick")
	t.Cleanup(func() { sys.Real{}.Run("", "zfs", "unmount", "-f", sp+"/shares/pick") })
	run("zfs", "create", "-o", "mountpoint="+dmp, dp+"/shares/files")
	t.Cleanup(func() { sys.Real{}.Run("", "zfs", "unmount", "-f", dp+"/shares/files") })

	put := func(rel string, n int) {
		p := filepath.Join(smp, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		b := make([]byte, n)
		rand.Read(b)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 30; i++ {
		put(fmt.Sprintf("keep/small/f%02d", i), 20<<10)
	}
	put("keep/big.bin", 4<<20)
	for _, n := range []string{"ro.txt", "chm.txt", "mod.txt", "del.txt", "ren.txt", "out/o1", "deep/a/b/c/d/e.txt"} {
		put("keep/"+n, 1000)
	}
	put("skip/x", 1000)
	put("skip/in/i1", 1000)
	os.Symlink("../skip/x", filepath.Join(smp, "keep/link"))
	run("setfacl", "-m", "everyone@:read_data::allow", filepath.Join(smp, "keep/chm.txt"))
	run("chflags", "uarch", filepath.Join(smp, "keep/mod.txt"))
	// ACL entries for a user on both sides (operator) and for one the target does not have (www:
	// both sides are this machine, so mvLookup takes www out of the target's names)
	put("keep/acl.txt", 100)
	run("setfacl", "-m", "u:operator:read_data::allow,u:www:read_data::allow", filepath.Join(smp, "keep/acl.txt"))

	// the two keelNAS: the source's port with one token; the target with the share files
	src := &Server{Sys: sys.Real{}, StatePath: t.TempDir() + "/state.json", Log: lg, Version: "test",
		st: &State{Pools: []Pool{{Name: sp}}, Snapshots: DefaultRetention}}
	src.st.normalize()
	dst := &Server{Sys: sys.Real{}, StatePath: t.TempDir() + "/state.json", Log: lg, Version: "test", syncJobs: true,
		st: &State{Pools: []Pool{{Name: dp}}, Snapshots: DefaultRetention, Users: []User{{Name: "mvtest", UID: 2999}},
			Shares: []Share{{Name: "files", Dataset: dp + "/shares/files", RW: []string{"mvtest"}}}}}
	dst.st.normalize()
	sb := make([]byte, 32)
	rand.Read(sb)
	secret := base64.RawURLEncoding.EncodeToString(sb)
	src.st.MoveTokens = []MoveToken{{ID: "real2", Hash: tokenHash(secret), Host: "127.0.0.1"}}
	src.mvl.addr = "127.0.0.1:0"
	src.moveListen()
	defer func() { src.st.MoveTokens = nil; src.moveListen() }()
	_, pin, _ := src.moveCert()
	_, port, _ := net.SplitHostPort(src.moveListening())
	line := "kbk1.127.0.0.1:" + port + "." + secret + "." + pin
	ts := httptest.NewServer(dst.Handler())
	defer ts.Close()

	// what tar -c is asked for; the first stream cut after 300 KiB; the target's files when it broke
	var mu sync.Mutex
	var asked []string
	cut := true
	brokeWith := map[string]int64{}
	oldL := mvLookup
	defer func() { mvLookup = oldL }()
	mvLookup = func(s *Server) (map[string]int, map[string]int) {
		u, g := oldL(s)
		delete(u, "www")
		return u, g
	}
	oldC, oldX, oldW := mvTarC, mvTarX, mvRetryWait
	defer func() { mvTarC, mvTarX, mvRetryWait = oldC, oldX, oldW }()
	mvRetryWait = 0
	mvTarC = func(ctx context.Context, dir string, recurse bool, paths []string) (io.ReadCloser, error) {
		mu.Lock()
		asked = append(asked, fmt.Sprintf("%v %s", recurse, strings.Join(paths, "|")))
		c := cut
		cut = false
		mu.Unlock()
		rc, err := oldC(ctx, dir, recurse, paths)
		if err != nil || !c {
			return rc, err
		}
		return &cutReader{io.LimitReader(rc, 300<<10), rc}, nil
	}
	first := true
	mvTarX = func(ctx context.Context, dir string, stream io.Reader) error {
		err := oldX(ctx, dir, stream)
		mu.Lock()
		defer mu.Unlock()
		if first {
			first = false
			t.Logf("first tar -x: %v", err)
			filepath.WalkDir(filepath.Join(dir, "keep"), func(p string, d fs.DirEntry, e error) error {
				if e == nil && d.Type().IsRegular() {
					fi, _ := d.Info()
					rel, _ := filepath.Rel(dir, p)
					brokeWith[rel] = fi.Size()
				}
				return nil
			})
		}
		return err
	}

	c, m := do(t, ts, "POST", "/v1/moves/pick", `{"token":"`+line+`","dataset":"`+sp+`/shares/pick"}`)
	if c != 200 {
		t.Fatalf("pick %d %v", c, m)
	}
	id := m["move"].(map[string]any)["id"].(string)
	var top map[string]any
	for i := 0; i < 600; i++ {
		_, top = do(t, ts, "GET", "/v1/moves/"+id+"/tree", ``)
		if top["counting"] == false {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("top: %v", top)
	body := `{"paths":["keep"],"share":"files","owner":"mvtest"}`
	if p := pickPlanOf(t, ts, id, body); !p.OK || p.Selected < 4<<20 {
		t.Fatalf("plan %+v", p)
	}
	c, m = do(t, ts, "POST", "/v1/moves/"+id+"/start", body)
	if c != 200 || m["state"] != "received" {
		t.Fatalf("start %d %v", c, m)
	}
	task := dst.mvGet(id)
	if !task.Pick.Check.OK {
		t.Errorf("check %+v", task.Pick.Check)
	}
	// resumed: asked only for what was missing or not whole
	mu.Lock()
	if len(asked) < 2 || !strings.HasPrefix(asked[0], "true keep") {
		t.Fatalf("tar calls %q", asked)
	}
	resumed := strings.Split(strings.TrimPrefix(asked[1], "false "), "|")
	whole := 0
	for rel, n := range brokeWith {
		fi, err := os.Lstat(filepath.Join(smp, rel))
		if err == nil && fi.Size() == n {
			whole++
			// the file written last looks whole (bsdtar fills a cut file up to its size) and
			// is asked for again; any other whole file must not be
			if slices.Contains(resumed, rel) && rel != "keep/big.bin" {
				t.Errorf("%s was whole here and asked for again", rel)
			}
		}
	}
	t.Logf("break: %d files here, %d whole; resumed with %d entries", len(brokeWith), whole, len(resumed))
	mu.Unlock()

	snapDir := filepath.Join(smp, ".zfs/snapshot", task.Pick.Snap)
	// keep/acl.txt differs on purpose (www's entry is left out): checked on its own
	noACL := func(m string) string {
		return strings.Join(slices.DeleteFunc(strings.Split(m, "\n"), func(l string) bool { return strings.HasPrefix(l, "keep/acl.txt ") }), "\n")
	}
	same := func(a, b string) {
		t.Helper()
		if x, y := noACL(realManifest(t, a, "keep")), noACL(realManifest(t, b, "keep")); x != y {
			t.Errorf("differ:\n%s\n---\n%s", x, y)
		}
	}
	same(snapDir, dmp)
	acl := run("getfacl", "-q", filepath.Join(dmp, "keep/acl.txt"))
	t.Logf("keep/acl.txt here:\n%s", acl)
	if !strings.Contains(acl, "user:operator:") || strings.Contains(acl, "www") || strings.Contains(acl, "user:80:") {
		t.Errorf("keep/acl.txt here:\n%s", acl)
	}
	if tk := dst.mvGet(id); tk.Pick.ACLDropped != 1 || !slices.ContainsFunc(tk.Notes, func(n moveMsg) bool { return n.Code == "pick.acl" && n.Args[1] == "www" }) {
		t.Errorf("dropped %d, notes %q", tk.Pick.ACLDropped, tk.Notes)
	}

	// changes on the source
	put("keep/new.txt", 500)
	f, _ := os.OpenFile(filepath.Join(smp, "keep/mod.txt"), os.O_APPEND|os.O_WRONLY, 0)
	f.Write([]byte("more"))
	f.Close()
	os.Remove(filepath.Join(smp, "keep/del.txt"))
	os.Rename(filepath.Join(smp, "keep/ren.txt"), filepath.Join(smp, "keep/ren2.txt"))
	os.Chmod(filepath.Join(smp, "keep/chm.txt"), 0o600)
	os.ReadFile(filepath.Join(smp, "keep/ro.txt")) // atime=on: only read
	os.Rename(filepath.Join(smp, "keep/out"), filepath.Join(smp, "skip/out"))
	os.Rename(filepath.Join(smp, "skip/in"), filepath.Join(smp, "keep/in"))
	run("zpool", "sync", sp)
	c, m = do(t, ts, "GET", "/v1/moves/"+id+"/changes", ``)
	if c != 200 || m["same"] != false {
		t.Fatalf("changes %d %v", c, m)
	}
	ch := dst.mvGet(id).Pick.Changes
	names := func(cl mvChangeClass) []string {
		var l []string
		for _, e := range cl.Entries {
			l = append(l, e.Path)
		}
		return l
	}
	t.Logf("added %v modified %v deleted %v moved out %v dropped %d", names(ch.Added), names(ch.Modified), names(ch.Deleted), names(ch.MovedOut), ch.Dropped)
	for _, x := range []struct {
		cl   mvChangeClass
		want []string
		not  []string
	}{
		{ch.Added, []string{"keep/new.txt", "keep/ren2.txt", "keep/in"}, nil},
		{ch.Modified, []string{"keep/mod.txt", "keep/chm.txt"}, []string{"keep/ro.txt"}},
		{ch.Deleted, []string{"keep/del.txt", "keep/ren.txt"}, nil},
		{ch.MovedOut, []string{"keep/out"}, nil},
	} {
		got := names(x.cl)
		for _, w := range x.want {
			if !slices.Contains(got, w) {
				t.Errorf("%s not in %v", w, got)
			}
		}
		for _, w := range x.not {
			if slices.Contains(got, w) {
				t.Errorf("%s in %v (only read)", w, got)
			}
		}
	}
	// rerun: the target the same as the source now, a snapshot of the target from before
	c, m = do(t, ts, "POST", "/v1/moves/"+id+"/rerun", ``)
	if c != 200 || m["state"] != "received" {
		t.Fatalf("rerun %d %v", c, m)
	}
	task = dst.mvGet(id)
	if !task.Pick.Check.OK || len(task.Pick.Snapshots) != 1 {
		t.Errorf("after rerun %+v", task.Pick)
	}
	same(smp, dmp)
	if out := run("zfs", "list", "-H", "-o", "name", "-t", "snapshot", dp+"/shares/files"); !strings.Contains(out, task.Pick.Snapshots[0]) {
		t.Errorf("no target snapshot %s in\n%s", task.Pick.Snapshots[0], out)
	}
	// finish: the source keeps no keelmove- snapshot, no hold
	if c, m := do(t, ts, "POST", "/v1/moves/"+id+"/finish", ``); c != 200 || m["state"] != "done" {
		t.Fatalf("finish %d %v", c, m)
	}
	if out := run("zfs", "list", "-H", "-o", "name", "-t", "snapshot", "-r", sp); strings.Contains(out, MovePrefix) {
		t.Errorf("source keeps\n%s", out)
	}
}

type cutReader struct {
	io.Reader
	rc io.ReadCloser
}

func (c *cutReader) Close() error {
	c.rc.Close()
	return fmt.Errorf("cut on purpose")
}

// realManifest: path, kind, mode, flags, NFSv4 ACL and sha256 of everything below root/rel.
func realManifest(t *testing.T, root, rel string) string {
	t.Helper()
	var l []string
	filepath.WalkDir(filepath.Join(root, rel), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		r, _ := filepath.Rel(root, p)
		fi, _ := os.Lstat(p)
		switch {
		case fi.IsDir():
			l = append(l, r+" dir")
		case fi.Mode()&os.ModeSymlink != 0:
			x, _ := os.Readlink(p)
			l = append(l, r+" link "+x)
		default:
			b, _ := os.ReadFile(p)
			sum := sha256.Sum256(b)
			flags, _ := sys.Real{}.Run("", "stat", "-f", "%Sf", p)
			acl, _ := sys.Real{}.Run("", "getfacl", "-q", p)
			l = append(l, fmt.Sprintf("%s %v %s %s [%s]", r, fi.Mode(), hex.EncodeToString(sum[:8]), strings.TrimSpace(flags), strings.Join(strings.Fields(acl), " ")))
		}
		return nil
	})
	sort.Strings(l)
	return strings.Join(l, "\n")
}
