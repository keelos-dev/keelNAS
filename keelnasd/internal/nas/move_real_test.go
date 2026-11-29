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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"keelnas/internal/sys"
)

// TestRealMove moves three datasets and a zvol between two scratch pools with real ZFS
// (FreeBSD only; KEELNAS_REAL_MOVE=SRCPOOL,DSTPOOL, both empty pools that may be written to).
// a takes all its snapshots, b every second one, c none; the first stream of a is cut after
// 1 MiB and resumed. Afterwards each picked snapshot's files have the same sha256 on both
// sides, the target has exactly the picked snapshots plus the end one, and the zvol is the
// same. No apply: neither side's settings are committed (that would start Samba and ctld).
func TestRealMove(t *testing.T) {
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
	t.Cleanup(func() {
		for _, d := range []string{sp + "/shares", sp + "/luns", dp + "/shares", dp + "/luns"} {
			sys.Real{}.Run("", "zfs", "release", "-r", moveHoldTag, d)
			sys.Real{}.Run("", "zfs", "destroy", "-R", d)
		}
	})
	src := &Server{Sys: sys.Real{}, StatePath: t.TempDir() + "/state.json", Log: lg, Version: "test",
		st: &State{Pools: []Pool{{Name: sp}}, Snapshots: DefaultRetention, LUNs: []LUN{{Name: "v0", Pool: sp, SizeGiB: 1}}}}
	src.st.normalize()
	dst := &Server{Sys: sys.Real{}, StatePath: t.TempDir() + "/state.json", Log: lg, Version: "test",
		st: &State{Pools: []Pool{{Name: dp}}, Snapshots: DefaultRetention}}
	dst.st.normalize()

	// the source's data: four snapshots of each dataset, files changing between them
	run("zfs", "create", "-o", "compression=lz4", sp+"/shares")
	run("zfs", "create", "-o", "canmount=off", sp+"/luns")
	snaps := []string{"keelnas-20261101-000000", "keelnas-20261102-000000", "keelnas-20261103-000000", "keelnas-20261104-000000"}
	for _, n := range []string{"a", "b", "c"} {
		ds := sp + "/shares/" + n
		run("zfs", "create", ds)
		mp := strings.TrimSpace(run("zfs", "get", "-H", "-o", "value", "mountpoint", ds))
		for i, sn := range snaps {
			buf := make([]byte, 3<<20)
			rand.Read(buf)
			os.WriteFile(filepath.Join(mp, fmt.Sprintf("f%d", i)), buf, 0o644)
			if i > 0 {
				os.Remove(filepath.Join(mp, fmt.Sprintf("f%d", i-1)))
			}
			run("zfs", "snapshot", "-o", ClassProp+"=daily", ds+"@"+sn)
		}
	}
	run("zfs", "create", "-V", "64M", "-o", "volmode=dev", sp+"/luns/v0")
	time.Sleep(time.Second)
	if f, err := os.OpenFile("/dev/zvol/"+sp+"/luns/v0", os.O_WRONLY, 0); err == nil {
		buf := make([]byte, 8<<20)
		rand.Read(buf)
		f.Write(buf)
		f.Close()
	} else {
		t.Fatal(err)
	}
	run("zfs", "snapshot", "-o", ClassProp+"=hourly", sp+"/luns/v0@keelnas-20261104-010000")

	// the port with one token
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
	p, err := dst.movePlanFor(ctx, moveReq{Token: line, Pool: dp, Items: []moveItemReq{
		{Dataset: sp + "/shares/a"},
		{Dataset: sp + "/shares/b", Snapshots: "pick", Pick: []string{snaps[0], snaps[2]}},
		{Dataset: sp + "/shares/c", Snapshots: "none"},
		{Dataset: sp + "/luns/v0"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !p.OK {
		t.Fatalf("plan %+v", p.Problems)
	}
	task := &MoveTask{ID: "real", State: "running", Source: p.Source, Pool: dp, Items: p.Items}
	// cut a's first stream after 1 MiB
	cut := true
	oldRecv, oldWait := mvRecv, mvRetryWait
	defer func() { mvRecv, mvRetryWait = oldRecv, oldWait }()
	mvRetryWait = 0
	mvRecv = func(ctx context.Context, stream io.Reader, args ...string) error {
		if cut && strings.HasSuffix(args[len(args)-1], "/shares/a") {
			cut = false
			err := oldRecv(ctx, io.LimitReader(stream, 1<<20), args...)
			t.Logf("cut: %v; token %q", err, dst.resumeToken(args[len(args)-1]))
			if err == nil {
				t.Error("a cut stream was taken")
			}
			return fmt.Errorf("cut on purpose")
		}
		return oldRecv(ctx, stream, args...)
	}
	for i := range task.Items {
		it := &task.Items[i]
		var out struct {
			Snap string `json:"snap"`
		}
		if err := mvCall(ctx, task.Source.backup(), "POST", "/backup/v1/snapshot", map[string]string{"ds": it.Source, "task": task.ID}, &out); err != nil {
			t.Fatal(err)
		}
		it.End = out.Snap
		var e struct {
			Bytes int64 `json:"bytes"`
		}
		if err := mvCall(ctx, task.Source.backup(), "POST", "/backup/v1/estimate", map[string]any{"ds": it.Source, "snaps": it.steps()}, &e); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: estimate %d", it.Source, e.Bytes)
		if err := dst.mvItem(ctx, task, i, newProg()); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s → %s: %d bytes, %v", it.Source, it.Target, it.Bytes, it.Done)
	}
	if cut {
		t.Error("the stream was never cut")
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
	for _, it := range task.Items {
		have := dst.snapsOf(it.Target)
		if len(have) != len(it.steps()) {
			t.Errorf("%s has %v, want %v", it.Target, have, it.steps())
		}
		for _, sn := range it.steps() {
			if !have[sn] {
				t.Errorf("%s@%s missing", it.Target, sn)
			}
		}
		if it.Type == "volume" {
			sum := func(dev string) string {
				// a zvol's device takes whole-sector reads only (os.ReadFile: EINVAL)
				return strings.TrimSpace(run("sha256", "-q", dev))
			}
			if a, b := sum("/dev/zvol/"+it.Source), sum("/dev/zvol/"+it.Target); a != b {
				t.Errorf("zvol %s differs", it.Target)
			}
			continue
		}
		mp := t.TempDir()
		// setting the mountpoint mounts it (a second `zfs mount` fails: already mounted)
		run("zfs", "set", "mountpoint="+mp, it.Target)
		t.Cleanup(func() { sys.Real{}.Run("", "zfs", "unmount", "-f", it.Target) }) // before TempDir's removal
		smp := strings.TrimSpace(run("zfs", "get", "-H", "-o", "value", "mountpoint", it.Source))
		for _, sn := range it.steps() {
			a, b := manifest(filepath.Join(smp, ".zfs/snapshot", sn)), manifest(filepath.Join(mp, ".zfs/snapshot", sn))
			if a != b || a == "" {
				t.Errorf("%s@%s: source\n%s\ntarget\n%s", it.Target, sn, a, b)
			}
		}
		if ro := strings.TrimSpace(run("zfs", "get", "-H", "-o", "value", "readonly", it.Target)); ro != "on" {
			t.Errorf("%s readonly=%s before finish", it.Target, ro)
		}
		run("zfs", "unmount", it.Target)
	}
	// the source drops its end snapshots for this token
	dst.mvReleaseEnds(ctx, task)
	if out := run("zfs", "list", "-H", "-t", "snapshot", "-o", "name", "-r", sp); strings.Contains(out, MovePrefix) {
		t.Errorf("end snapshots left:\n%s", out)
	}
}
