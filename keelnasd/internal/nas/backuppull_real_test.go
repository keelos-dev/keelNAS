package nas

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"keelnas/internal/sys"
)

// TestRealFetch runs a fetch against a real source with real ZFS (FreeBSD only; set
// KEELNAS_REAL_TOKEN to a pull token and KEELNAS_REAL_POOL to a scratch pool). It fetches
// twice (the second time with KEELNAS_REAL_AGAIN=1 after a new snapshot on the source).
func TestRealFetch(t *testing.T) {
	tok, pool := os.Getenv("KEELNAS_REAL_TOKEN"), os.Getenv("KEELNAS_REAL_POOL")
	if tok == "" || pool == "" {
		t.Skip("KEELNAS_REAL_TOKEN / KEELNAS_REAL_POOL not set")
	}
	host, port, sec, pin, err := ParsePullToken(tok)
	if err != nil {
		t.Fatal(err)
	}
	if h := os.Getenv("KEELNAS_REAL_HOST"); h != "" { // the test VM reaches its own keelMail by another name
		host = h
	}
	dir := os.Getenv("KEELNAS_REAL_DIR") // the key stays between runs
	if dir == "" {
		dir = t.TempDir()
	}
	s := &Server{Sys: sys.Real{}, StatePath: dir + "/state.json", Log: log.New(os.Stderr, "", log.LstdFlags)}
	src := BackupSource{Name: "real", Host: host, Port: port, Secret: sec, Pin: pin, Pool: pool}
	if in, err := bkGetInfo(context.Background(), src); err == nil && in.Stream != "zfs" {
		src.Stream = in.Stream // a source without ZFS (docs/10)
	}
	snap, n, err := s.bkFetch(context.Background(), src, BackupKeep{Daily: 30, Monthly: 12})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fetched %s, %d bytes", snap, n)
	out, _ := s.Sys.Run("", "zfs", "list", "-H", "-t", "all", "-o", "name,encryption,readonly,mountpoint,mounted", "-r", pool+"/"+BackupDS)
	t.Logf("\n%s", out)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\t")
		if f[1] != "aes-256-gcm" || (!strings.Contains(f[0], "@") && ((f[3] != "none" && f[3] != "legacy") || f[4] != "no")) {
			t.Errorf("not encrypted or mountable: %s", line)
		}
	}
	// the archive inside the copy (keelMail docs/09): mounted read-only and searched
	if os.Getenv("KEELNAS_REAL_ARCHIVE") != "" {
		src.Kind = "keelmail"
		now := time.Now().UTC()
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		res, total, missing, err := s.archSearch(src, ArchQuery{From: day.AddDate(0, 0, -1), To: day, Body: os.Getenv("KEELNAS_REAL_ARCHIVE")})
		t.Logf("archive: %d found, missing %v, err %v", total, missing, err)
		for _, e := range res {
			_, text, raw, err := s.archOpen(src, e.Snap, e.ID)
			t.Logf("  %s %s %q from %s: text %q, eml %d bytes, err %v", e.T.Format(time.RFC3339), e.Dir, e.Subject, e.Snap, text, len(raw), err)
		}
		if err != nil || total == 0 {
			t.Errorf("nothing found in the copy")
		}
		if out, _ := s.Sys.Run("", "mount", "-p"); strings.Contains(out, archMountRoot) {
			t.Errorf("left mounted: %s", out)
		}
	}
}

// TestRealTar fetches from a tar source (the test's own, docs/10) into a real pool (FreeBSD
// only; set KEELNAS_REAL_POOL to a scratch pool): a good day, a day with one block changed and
// a file gone, a cut stream, a good day again; then the properties and what each snapshot holds.
func TestRealTar(t *testing.T) {
	pool := os.Getenv("KEELNAS_REAL_POOL")
	if pool == "" {
		t.Skip("KEELNAS_REAL_POOL not set")
	}
	rnd := make([]byte, 64<<20) // 64 MiB that do not compress
	rand.Read(rnd)
	big := string(rnd)
	src := &tarSource{secret: "Sekret-sekret-sekret-1", snap: "app-d-2026-12-06", files: map[string]string{
		"data/app.db": big, "data/files/2026/見積書.pdf": "pdf one", "data/files/2026/b.txt": "bee", "app/server.py": "print()"}}
	srv := httptest.NewTLSServer(src)
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	host, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	pn, _ := strconv.Atoi(port)
	s := &Server{Sys: sys.Real{}, StatePath: t.TempDir() + "/state.json", Log: log.New(os.Stderr, "", log.LstdFlags)}
	b := BackupSource{Name: "tarsrc", Stream: "tar", Host: host, Port: pn, Secret: src.secret, Pin: hex.EncodeToString(sum[:]), Pool: pool}
	ds := pool + "/" + BackupDS + "/" + b.Name
	keep := BackupKeep{Daily: 30, Monthly: 12}
	zfs := func(args ...string) string {
		out, err := s.Sys.Run("", "zfs", args...)
		if err != nil {
			t.Logf("zfs %v: %v", args, err)
		}
		return strings.TrimSpace(out)
	}
	fetch := func(wantErr string) {
		t.Helper()
		snap, n, err := s.bkFetch(context.Background(), b, keep)
		t.Logf("fetch: %q, %d bytes, err %v; written %s, used %s", snap, n, err, zfs("get", "-H", "-p", "-o", "value", "written", ds), zfs("get", "-H", "-p", "-o", "value", "used", ds))
		if (err == nil) != (wantErr == "") || (err != nil && !strings.Contains(err.Error(), wantErr)) {
			t.Fatalf("want error %q, got %v", wantErr, err)
		}
	}
	src.cut = true
	fetch("without its manifest")
	if _, err := s.Sys.Run("", "zfs", "list", "-H", "-o", "name", ds); err == nil {
		t.Errorf("a failed first fetch left %s", ds)
	}
	src.cut = false
	fetch("")
	src.snap = "app-d-2026-12-07"
	src.files["data/app.db"] = big[:1<<20] + "X" + big[1<<20+1:]
	delete(src.files, "data/files/2026/b.txt")
	fetch("")
	// one block of 64 MiB changed: the second snapshot must cost far less than the whole
	if u, _ := strconv.ParseInt(zfs("get", "-H", "-p", "-o", "value", "used", ds+"@app-d-2026-12-06"), 10, 64); u > 4<<20 || u < 100<<10 {
		t.Errorf("the first snapshot holds %d bytes of its own after one changed block", u)
	}
	src.snap = "app-d-2026-12-08"
	src.files["data/new.txt"] = "new"
	src.cut = true
	fetch("without its manifest")
	src.cut = false
	out := zfs("list", "-H", "-t", "all", "-o", "name,encryption,readonly,mountpoint,mounted,exec,setuid", "-r", ds)
	t.Logf("\n%s", out)
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if f[1] != "aes-256-gcm" || (!strings.Contains(f[0], "@") && (f[2] != "on" || f[3] != "legacy" || f[4] != "no" || f[5] != "off" || f[6] != "off")) {
			t.Errorf("properties: %s", line)
		}
	}
	if n := strings.Count(out, "@"); n != 2 {
		t.Errorf("%d snapshots after a failed third fetch", n)
	}
	look := func(snap string) map[string]int {
		mp, umount, err := s.mountSnap(ds, snap)
		if err != nil {
			t.Fatal(err)
		}
		defer umount()
		got := map[string]int{}
		for k, v := range tree(t, mp, true) {
			got[k] = len(v)
		}
		delete(got, bkManifest)
		return got
	}
	if got := look("app-d-2026-12-06"); len(got) != 4 || got["data/files/2026/b.txt"] != 3 {
		t.Errorf("day one: %v", got)
	}
	if got := look("app-d-2026-12-07"); len(got) != 3 || got["data/files/2026/見積書.pdf"] != 7 || got["data/app.db"] != len(big) {
		t.Errorf("day two: %v", got)
	}
	fetch("")
	if got := look("app-d-2026-12-08"); len(got) != 4 || got["data/new.txt"] != 3 {
		t.Errorf("day three: %v", got)
	}
	// taking day one out again
	s.st = &State{Backups: []BackupSource{b}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/v1/backups/tarsrc/download?snap=app-d-2026-12-06", nil)
	req.Header.Set(StreamHeader, "1")
	s.Handler().ServeHTTP(rec, req)
	if err := bkUnpack(context.Background(), t.TempDir(), rec.Body, "app-d-2026-12-06", 1<<30, -1); rec.Code != 200 || err != nil {
		t.Errorf("download: %d, %v", rec.Code, err)
	}
	if m := zfs("get", "-H", "-o", "value", "mounted", ds); m != "no" {
		t.Errorf("left mounted: %s", m)
	}
}
