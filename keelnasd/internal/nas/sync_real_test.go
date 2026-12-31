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
	"sync/atomic"
	"testing"
	"time"

	"keelnas/internal/sys"
)

// TestRealSync keeps a share and a zvol in sync between two scratch pools with real ZFS
// (FreeBSD only; KEELNAS_REAL_SYNC=SRCPOOL,DSTPOOL, both empty pools that may be written to):
// the first run (full + -I, the first stream cut after 1 MiB and resumed), a second run after
// changes on the source (the point and its hold move), a snapshot made here (refused as
// diverged, then rolled back with adopt), the keep rule, and promote. No apply.
func TestRealSync(t *testing.T) {
	pools := strings.Split(os.Getenv("KEELNAS_REAL_SYNC"), ",")
	if len(pools) != 2 || pools[0] == "" || pools[1] == "" {
		t.Skip("KEELNAS_REAL_SYNC=SRCPOOL,DSTPOOL not set")
	}
	sp, dp := pools[0], pools[1]
	lg := log.New(os.Stderr, "", log.LstdFlags)
	try := func(name string, args ...string) (string, error) { return sys.Real{}.Run("", name, args...) }
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := try(name, args...)
		if err != nil {
			t.Fatalf("%s %v: %v: %s", name, args, err, out)
		}
		return out
	}
	t.Cleanup(func() {
		for _, d := range []string{sp + "/shares", sp + "/luns", dp + "/shares", dp + "/luns"} {
			try("zfs", "release", "-r", moveHoldTag, d)
			try("zfs", "destroy", "-R", d)
		}
	})
	src := &Server{Sys: sys.Real{}, StatePath: t.TempDir() + "/state.json", Log: lg, Version: "test", noApply: true,
		st: &State{Pools: []Pool{{Name: sp}}, Snapshots: Retention{Hourly: 30, Daily: 9, Weekly: 5},
			Shares: []Share{{Name: "a", Dataset: sp + "/shares/a", RW: []string{"alice"}}}, LUNs: []LUN{{Name: "v0", Pool: sp, SizeGiB: 1}}}}
	src.st.normalize()
	dst := &Server{Sys: sys.Real{}, StatePath: t.TempDir() + "/state.json", Log: lg, Version: "test", noApply: true,
		st: &State{Pools: []Pool{{Name: dp}}, Snapshots: DefaultRetention}}
	dst.st.normalize()

	run("zfs", "create", "-o", "compression=lz4", "-o", "canmount=off", sp+"/shares")
	run("zfs", "create", "-o", "canmount=off", sp+"/luns")
	a := sp + "/shares/a"
	amp := t.TempDir()
	run("zfs", "create", "-o", "mountpoint="+amp, "-o", "recordsize=1M", a)
	t.Cleanup(func() { try("zfs", "unmount", "-f", a) })
	write := func(name string, mib int) {
		buf := make([]byte, mib<<20)
		rand.Read(buf)
		if err := os.WriteFile(filepath.Join(amp, name), buf, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i, sn := range []string{"keelnas-20261101-000000", "keelnas-20261102-000000", "keelnas-20261103-000000"} {
		write(fmt.Sprintf("f%d", i), 3)
		run("zfs", "snapshot", "-o", ClassProp+"=daily", a+"@"+sn)
	}
	write("now", 2) // after the last snapshot: only the sync point has it
	run("zfs", "create", "-V", "64M", "-o", "volmode=dev", sp+"/luns/v0")
	time.Sleep(time.Second)
	f, err := os.OpenFile("/dev/zvol/"+sp+"/luns/v0", os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8<<20)
	rand.Read(buf)
	f.Write(buf)
	f.Close()

	sb := make([]byte, 32)
	rand.Read(sb)
	secret := base64.RawURLEncoding.EncodeToString(sb)
	src.st.MoveTokens = []MoveToken{{ID: "real1", Hash: tokenHash(secret), Host: "127.0.0.1"}}
	src.mvl.addr = "127.0.0.1:0"
	src.moveListen()
	defer func() { src.st.MoveTokens = nil; src.moveListen() }()
	_, pin, _ := src.moveCert()
	_, port, _ := net.SplitHostPort(src.moveListening())
	line := "kbk1.127.0.0.1:" + port + "." + secret + "." + pin

	ctx := context.Background()
	p, err := dst.syncPlanFor(ctx, syncReq{Token: line, Pool: dp, Items: []string{a}})
	if err != nil {
		t.Fatal(err)
	}
	if !p.OK || p.Items[0].Mode != "new" || p.Items[0].Estimate < 10<<20 {
		t.Fatalf("plan %+v %+v", p.Problems, p.Items)
	}
	job := SyncJob{ID: "real", Source: p.Source, Pool: dp, Follow: true, Created: time.Now().UTC().Format(time.RFC3339),
		Items: []SyncItem{p.Items[0].SyncItem}}
	if err := dst.syncAdd(job); err != nil {
		t.Fatal(err)
	}
	cut := true
	oldRecv, oldWait := mvRecv, mvRetryWait
	defer func() { mvRecv, mvRetryWait = oldRecv, oldWait }()
	mvRetryWait = 0
	mvRecv = func(ctx context.Context, stream io.Reader, args ...string) error {
		if cut && strings.HasSuffix(args[len(args)-1], "/shares/a") {
			cut = false
			if err := oldRecv(ctx, io.LimitReader(stream, 1<<20), args...); err == nil {
				t.Error("a cut stream was taken")
			}
			t.Logf("cut; token %q", dst.resumeToken(args[len(args)-1]))
			return fmt.Errorf("cut on purpose")
		}
		return oldRecv(ctx, stream, args...)
	}
	sync := func() error { return dst.syRun(ctx, "real", &atomic.Int64{}) }
	names := func(s *Server, ds string) []string {
		var l []string
		for _, x := range s.syncSnaps(ds) {
			l = append(l, x.Name)
		}
		return l
	}
	manifest := func(root string) string {
		var l []string
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			b, _ := os.ReadFile(p)
			sum := sha256.Sum256(b)
			rel, _ := filepath.Rel(root, p)
			l = append(l, rel+" "+hex.EncodeToString(sum[:]))
			return nil
		})
		sort.Strings(l)
		return strings.Join(l, "\n")
	}
	da, dv := dp+"/shares/a", dp+"/luns/v0"
	t.Cleanup(func() { try("zfs", "unmount", "-f", da) })
	same := func(what string) {
		t.Helper()
		dmp := strings.TrimSpace(run("zfs", "get", "-H", "-o", "value", "mountpoint", da))
		for _, sn := range names(dst, da) {
			x, y := manifest(filepath.Join(amp, ".zfs/snapshot", sn)), manifest(filepath.Join(dmp, ".zfs/snapshot", sn))
			if x != y || x == "" {
				t.Errorf("%s: %s@%s: source\n%s\ntarget\n%s", what, da, sn, x, y)
			}
		}
	}

	// the first run: the share (resumed once), and the LUN that joins by itself
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	if cut {
		t.Error("the stream was never cut")
	}
	l := names(dst, da)
	p1 := points(l)
	if len(l) != 4 || len(p1) != 1 {
		t.Fatalf("after the first run: %v", l)
	}
	same("first run")
	if got := strings.TrimSpace(run("zfs", "get", "-H", "-o", "value", "readonly,mountpoint,mounted,recordsize", da)); got != "on\n/sync/"+da+"\nyes\n128K" {
		t.Errorf("the copy's properties: %q", got)
	}
	if out := run("zfs", "get", "-H", "-o", "value", ClassProp, da+"@keelnas-20261102-000000"); strings.TrimSpace(out) != "daily" {
		t.Errorf("class here: %q", out)
	}
	if out := run("zfs", "holds", "-H", a+"@"+p1[0]); !strings.Contains(out, moveHoldTag) {
		t.Errorf("the point is not held on the source: %q", out)
	}
	if lv := names(dst, dv); len(lv) != 1 {
		t.Errorf("the LUN did not join: %v", lv)
	}
	sum := func(dev string) string { return strings.TrimSpace(run("sha256", "-q", dev)) }
	if x, y := sum("/dev/zvol/"+sp+"/luns/v0"), sum("/dev/zvol/"+dv); x != y {
		t.Error("the zvol differs")
	}
	st, _, _ := dst.syGet("real")
	t.Logf("first run: %+v", *st.Items[a])
	if sv := src.servedList(); len(sv) != 1 || sv[0].Datasets != 2 {
		t.Errorf("served %+v", sv)
	}
	// behind: nothing right after a run, something after a write
	behindA := func() syncBehind {
		run("zpool", "sync", sp) // written@ counts what is on disk
		bh, e := dst.syBehind(ctx, dst.State().Syncs[0], true)
		for _, x := range bh {
			if x.Dataset == a {
				return x
			}
		}
		t.Fatalf("behind: %+v %s", bh, e)
		return syncBehind{}
	}
	if b := behindA(); b.Written != 0 || b.Snapshots != 0 {
		t.Errorf("behind right after a run: %+v", b)
	}

	// changes on the source: a file more, one less, an hourly snapshot
	time.Sleep(1100 * time.Millisecond) // a new second: a new point's name
	write("later", 2)
	os.Remove(filepath.Join(amp, "f0"))
	run("zfs", "snapshot", "-o", ClassProp+"=hourly", a+"@keelnas-20261103-010000")
	write("latest", 1)
	if b := behindA(); b.Written == 0 || b.Snapshots != 1 {
		t.Errorf("behind after the changes: %+v", b)
	}
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	l = names(dst, da)
	p2 := points(l)
	if len(l) != 5 || len(p2) != 1 || p2[0] == p1[0] || !slices.Contains(l, "keelnas-20261103-010000") {
		t.Fatalf("after the second run: %v", l)
	}
	same("second run")
	if sp := points(names(src, a)); len(sp) != 1 || sp[0] != p2[0] {
		t.Errorf("points on the source: %v", sp)
	}

	// a snapshot made here: nothing is destroyed without a word
	time.Sleep(1100 * time.Millisecond)
	run("zfs", "snapshot", da+"@local")
	write("more", 1)
	if err := sync(); err == nil {
		t.Fatal("a copy with a snapshot of its own went on")
	}
	st, _, _ = dst.syGet("real")
	if st.Items[a].Code != "diverged" || !slices.Contains(names(dst, da), "local") {
		t.Fatalf("diverged: %+v", *st.Items[a])
	}
	if sp := points(names(src, a)); len(sp) != 1 || sp[0] != p2[0] {
		t.Errorf("points on the source after the refused run: %v", sp)
	}
	dst.syJobUpdate("real", func(_ *State, j *SyncJob) bool { j.Items[0].Adopt = true; return true })
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	if l = names(dst, da); slices.Contains(l, "local") || len(points(l)) != 1 || dst.State().Syncs[0].Items[0].Adopt {
		t.Fatalf("after the adoption: %v", l)
	}
	same("after the adoption")

	// the keep rule: one day for dailies, no month firsts: the old dailies go, the hourly stays
	dst.syJobUpdate("real", func(_ *State, j *SyncJob) bool { j.Keep = &SyncKeep{Hourly: 5, Days: 1, Months: 0}; return true })
	time.Sleep(1100 * time.Millisecond)
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	// the snapshots were made today (their creation counts, not their names): all stay
	if l = names(dst, da); len(l) != 5 {
		t.Errorf("after a run with a short keep rule: %v", l)
	}

	// promote: the source is behind (latest file) → refused; with force it goes through
	write("unsynced", 1)
	run("zpool", "sync", sp)
	ts := httptest.NewServer(dst.Handler())
	defer ts.Close()
	if c, m := do(t, ts, "POST", "/v1/syncs/real/promote", `{}`); c != 409 {
		t.Fatalf("promote while behind: %d %v", c, m)
	}
	c, m := do(t, ts, "POST", "/v1/syncs/real/promote", `{"force":true}`)
	if c != 200 {
		t.Fatalf("promote: %d %v", c, m)
	}
	t.Logf("promote: %v", m)
	if got := strings.TrimSpace(run("zfs", "get", "-H", "-o", "value", "readonly,mountpoint,mounted", da)); got != "off\n/shares/a\nyes" {
		t.Errorf("after promote: %q", got)
	}
	if l = names(dst, da); len(points(l)) != 0 || len(l) != 4 {
		t.Errorf("snapshots after promote: %v", l)
	}
	if sp := points(names(src, a)); len(sp) != 0 {
		t.Errorf("points on the source after promote: %v", sp)
	}
	ns := dst.State()
	if sh := ns.Share("a"); sh == nil || sh.Dataset != da || ns.LUN("v0") == nil || len(ns.Syncs) != 0 || ns.Snapshots.Hourly != 30 {
		t.Errorf("state after promote: %+v", ns)
	}
	if err := os.WriteFile("/shares/a/written-after-promote", []byte("x"), 0o644); err != nil {
		t.Errorf("the promoted share is not writable: %v", err)
	}
}
