package nas

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"

	"keelnas/internal/sys"
)

// TestRealMoveRemap: the remap walk of "搬完后改属主" (docs/09 §11.9) on real ZFS (FreeBSD,
// as root; KEELNAS_REAL_MOVE=SRCPOOL,DSTPOOL, only DSTPOOL is used: both "sides" are this
// machine, so the id map is given directly). A dataset with files of two numeric uids that
// swap (3001 ↔ 3002), a group that moves (3101 → 3102), NFSv4 ACL entries user:N / group:N,
// a symbolic link, a hard link and a tree of 300 files; an older snapshot made before. The
// first walk is cut off after 100 changes (as a restart would), the second rolls back to
// keelmove-remap-<task> and walks again. Afterwards: every owner and ACL id is the original
// one mapped once, the contents are the same, the remap snapshot is gone, the older snapshot
// still shows the old numbers.
func TestRealMoveRemap(t *testing.T) {
	pools := strings.Split(os.Getenv("KEELNAS_REAL_MOVE"), ",")
	if len(pools) != 2 || pools[0] == "" || pools[1] == "" {
		t.Skip("KEELNAS_REAL_MOVE=SRCPOOL,DSTPOOL not set")
	}
	dp := pools[1]
	ds := dp + "/remap3"
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := sys.Real{}.Run("", name, args...)
		if err != nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return out
	}
	mp := t.TempDir()
	// creating it with a mountpoint mounts it; the cleanup runs before TempDir's removal
	run("zfs", "create", "-o", "mountpoint="+mp, "-o", "aclmode=passthrough", "-o", "aclinherit=passthrough", ds)
	t.Cleanup(func() {
		sys.Real{}.Run("", "zfs", "unmount", "-f", ds)
		sys.Real{}.Run("", "zfs", "destroy", "-r", ds)
	})
	dst := &Server{Sys: sys.Real{}, StatePath: t.TempDir() + "/state.json", Log: log.New(os.Stderr, "", log.LstdFlags), Version: "test",
		st: &State{Pools: []Pool{{Name: dp}}, Snapshots: DefaultRetention}}
	dst.st.normalize()

	// the tree: owner per path (uid, gid), ACL entries per path
	type want struct{ uid, gid int }
	orig := map[string]want{}
	mk := func(rel string, uid, gid int, dir bool) {
		p := filepath.Join(mp, rel)
		if dir {
			if err := os.MkdirAll(p, 0o770); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(p, []byte("the content of "+rel+strings.Repeat(".", len(rel)*37)), 0o660); err != nil {
			t.Fatal(err)
		}
		if err := os.Lchown(p, uid, gid); err != nil {
			t.Fatal(err)
		}
		orig[rel] = want{uid, gid}
	}
	mk("a", 3001, 3101, false)
	mk("b", 3002, 3101, false)
	mk("c", 3003, 3100, false) // nobody mapped
	mk("h1", 3001, 3100, false)
	if err := os.Link(filepath.Join(mp, "h1"), filepath.Join(mp, "h2")); err != nil {
		t.Fatal(err)
	}
	orig["h2"] = orig["h1"]
	if err := os.Symlink("a", filepath.Join(mp, "link")); err != nil {
		t.Fatal(err)
	}
	os.Lchown(filepath.Join(mp, "link"), 3002, 3101)
	orig["link"] = want{3002, 3101}
	mk("sub", 3002, 3101, true)
	var subFiles []string
	for i := range 300 {
		rel := fmt.Sprintf("sub/d%d/f%03d", i%10, i)
		if i < 10 {
			mk(filepath.Dir(rel), 3001, 3101, true)
		}
		mk(rel, 3001+i%2, 3101, false)
		subFiles = append(subFiles, filepath.Join(mp, rel))
	}
	mk(".", 3001, 3101, true)
	// NFSv4 ACL entries with the numbers (setfacl -m, many files per call)
	run("setfacl", "-m", "user:3001:rwxp::allow,group:3101:r::allow", filepath.Join(mp, "a"), filepath.Join(mp, "b"))
	run("setfacl", "-m", "user:3002:rwxpDdaARWcCos:fd:allow", filepath.Join(mp, "sub"))
	run("setfacl", append([]string{"-m", "user:3001:rwxp::allow,user:3002:r::allow"}, subFiles[:150]...)...)
	run("setfacl", "-m", "user:3003:rwxp::allow", filepath.Join(mp, "c"))

	snapACL := func(p string) []string { return dst.readACLs([]string{p}, 1, "-n")[0] }
	aclBefore := map[string][]string{}
	for _, p := range append([]string{filepath.Join(mp, "a"), filepath.Join(mp, "b"), filepath.Join(mp, "c"), filepath.Join(mp, "sub")}, subFiles...) {
		aclBefore[p] = snapACL(p)
	}
	if !strings.Contains(strings.Join(aclBefore[filepath.Join(mp, "a")], " "), "user:3001:") {
		t.Fatalf("getfacl -n of a: %v", aclBefore[filepath.Join(mp, "a")])
	}
	manifest := func() string {
		var l []string
		filepath.WalkDir(mp, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			b, _ := os.ReadFile(p)
			sum := sha256.Sum256(b)
			rel, _ := filepath.Rel(mp, p)
			l = append(l, rel+" "+hex.EncodeToString(sum[:]))
			return nil
		})
		sort.Strings(l)
		return strings.Join(l, "\n")
	}
	before := manifest()
	run("zfs", "snapshot", ds+"@keelnas-old") // a received older version: keeps the old numbers

	um, gm := map[int]int{3001: 3002, 3002: 3001}, map[int]int{3101: 3102}
	task := &MoveTask{ID: "r3", State: "running", Phase: "remapping", Pool: dp,
		Items: []MoveItem{{Source: ds, Target: ds, Type: "filesystem"}},
		Remap: &MoveRemap{Users: []mvIDMap{{"x", 3001, 3002, false}, {"y", 3002, 3001, false}}, Groups: []mvIDMap{{"g", 3101, 3102, false}}}}
	oldB := remapBatch
	remapBatch = 64 // several getfacl batches
	defer func() { remapBatch = oldB }()

	// 1. cut off after 100 changes (a restart): the task says walking, the snapshot stays
	ctx, cancel := context.WithCancel(context.Background())
	oldL := remapLchown
	n := 0
	remapLchown = func(r *os.Root, rel string, uid, gid int) error {
		err := oldL(r, rel, uid, gid)
		if n++; n == 100 {
			cancel()
		}
		return err
	}
	err := dst.mvRemapItem(ctx, task, 0, um, gm, newProg())
	remapLchown = oldL
	if err == nil || task.Items[0].Remap.State != "walking" {
		t.Fatalf("the cut walk: %v %+v", err, task.Items[0].Remap)
	}
	if !dst.snapsOf(ds)[remapSnap("r3")] {
		t.Fatal("no remap snapshot after the cut")
	}
	// 2. again: rolled back, walked from the start
	if err := dst.mvRemapItem(context.Background(), task, 0, um, gm, newProg()); err != nil {
		t.Fatal(err)
	}
	r := task.Items[0].Remap
	t.Logf("remap %+v", r)
	if r.State != "done" || r.Redone != 1 || r.Files < 300 {
		t.Errorf("remap %+v", r)
	}
	// owners: mapped once (the hard link too)
	for rel, o := range orig {
		fi, err := os.Lstat(filepath.Join(mp, rel))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		st := fi.Sys().(*syscall.Stat_t)
		w := o
		if x, ok := um[o.uid]; ok {
			w.uid = x
		}
		if x, ok := gm[o.gid]; ok {
			w.gid = x
		}
		if int(st.Uid) != w.uid || int(st.Gid) != w.gid {
			t.Errorf("%s: %d:%d, was %d:%d, want %d:%d", rel, st.Uid, st.Gid, o.uid, o.gid, w.uid, w.gid)
		}
	}
	// ACL entries: mapped once
	for p, acl := range aclBefore {
		w, _ := remapACL(acl, um, gm)
		if got := snapACL(p); strings.Join(got, ",") != strings.Join(w, ",") {
			t.Errorf("%s: ACL\n%v\nwant\n%v", p, got, w)
		}
	}
	if after := manifest(); after != before {
		t.Errorf("contents changed:\n%s\n---\n%s", before, after)
	}
	if dst.snapsOf(ds)[remapSnap("r3")] {
		t.Error("the remap snapshot is still there")
	}
	// the older version keeps the source's numbers
	if fi, err := os.Lstat(filepath.Join(mp, ".zfs/snapshot/keelnas-old/a")); err != nil {
		t.Error(err)
	} else if st := fi.Sys().(*syscall.Stat_t); st.Uid != 3001 {
		t.Errorf("a in the older snapshot is uid %d", st.Uid)
	}
	if out := run("zfs", "holds", "-H", "-r", ds+"@keelnas-old"); strings.TrimSpace(out) != "" {
		t.Errorf("holds left: %s", out)
	}
}
