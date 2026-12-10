package nas

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// tarSource is a source without ZFS (docs/10): info says stream "tar", send gives the files of
// the newest snapshot as one tar with the manifest last. The fields below make it misbehave.
type tarSource struct {
	mu      sync.Mutex
	secret  string
	snap    string
	files   map[string]string
	cut     bool   // the stream ends before the manifest
	badSum  string // this file's sha256 in the manifest is wrong
	evil    string // "dotdot": a member ../x; "link": a symbolic link
	extra   bool   // a file the manifest does not name
	sends   []string
	dones   []string
	sentLen int
}

func (f *tarSource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+f.secret || r.TLS == nil || r.TLS.ServerName != backupSNI {
		w.WriteHeader(401)
		return
	}
	switch r.URL.Path {
	case "/backup/v1/info":
		json.NewEncoder(w).Encode(map[string]any{"format": 1, "kind": "webapp", "name": "業務システム", "host": "app.example.com", "stream": "tar",
			"snapshots": []map[string]any{{"name": f.snap, "kind": "daily", "time": time.Now().UTC()}}})
	case "/backup/v1/send":
		f.sends = append(f.sends, r.URL.RawQuery)
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		var names []string
		for n := range f.files {
			names = append(names, n)
		}
		sort.Strings(names)
		type mfile struct {
			Path   string `json:"path"`
			Size   int    `json:"size"`
			SHA256 string `json:"sha256"`
		}
		var l []mfile
		put := func(name, body string) {
			tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(body)), Mode: 0o777, Uid: 1000, Format: tar.FormatPAX})
			io.WriteString(tw, body)
		}
		switch f.evil {
		case "dotdot":
			put("../x", "out")
		case "link":
			tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "data/l", Linkname: "/etc/passwd"})
		}
		for _, n := range names {
			put(n, f.files[n])
			sum := sha256.Sum256([]byte(f.files[n]))
			if n == f.badSum {
				sum[0] ^= 1
			}
			l = append(l, mfile{n, len(f.files[n]), hex.EncodeToString(sum[:])})
		}
		if f.extra {
			put("data/unlisted", "x")
		}
		if !f.cut {
			mb, _ := json.Marshal(map[string]any{"format": 1, "kind": "webapp", "snapshot": f.snap, "files": l})
			put(bkManifest, string(mb))
			tw.Close()
		} else {
			tw.Flush()
		}
		f.sentLen = buf.Len()
		w.Header().Set("Content-Type", "application/x-tar")
		w.Write(buf.Bytes())
	case "/backup/v1/done":
		b, _ := io.ReadAll(r.Body)
		f.dones = append(f.dones, string(b))
	}
}

// tree reads a directory as path → contents; modes: every file must be 0600, every directory
// 0700 (what the unpacking makes, whatever the tar says).
func tree(t *testing.T, dir string, modes ...bool) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if len(modes) > 0 && p != dir && ((fi.IsDir() && fi.Mode().Perm() != 0o700) || (!fi.IsDir() && fi.Mode() != 0o600)) {
			t.Errorf("%s: mode %v", p, fi.Mode())
		}
		if fi.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[rel] = string(b)
		return nil
	})
	return out
}

func TestBackupTar(t *testing.T) {
	s, _, f, ts := newTestServer(t)
	s.syncJobs = true
	if c, m := do(t, ts, "POST", "/v1/storage", `{"disks":["vtbd1"]}`); c != 200 {
		t.Fatal(c, m)
	}
	big := strings.Repeat("0123456789abcdef", 3*bkTarChunk/16) // three blocks
	src := &tarSource{secret: "Sekret-sekret-sekret-1", snap: "app-d-2026-12-06", files: map[string]string{
		"data/app.db": big, "data/files/2026/見積書.pdf": "pdf one", "data/files/2026/b.txt": "bee", "app/server.py": "print()"}}
	srv := httptest.NewTLSServer(src)
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	token := "kbk1." + srv.Listener.Addr().String() + "." + src.secret + "." + hex.EncodeToString(sum[:])

	// zfs on keelNAS: a dataset is a directory, a snapshot a copy of it
	base := t.TempDir()
	live := func(d string) string { return filepath.Join(base, "live", strings.ReplaceAll(d, "/", "_")) }
	snapDir := func(d, n string) string { return filepath.Join(base, "snap", strings.ReplaceAll(d, "/", "_")+"@"+n) }
	var zmu sync.Mutex
	ds := map[string]bool{}
	snaps := map[string][]string{}
	props := map[string]string{}
	var created string
	oldMount, oldSnapDir := bkTarMount, bkTarSnapDir
	defer func() { bkTarMount, bkTarSnapDir = oldMount, oldSnapDir }()
	mounted := 0
	bkTarMount = func(_ *Server, d, _ string) (string, func() error, error) {
		zmu.Lock()
		defer zmu.Unlock()
		if props[d] != "readonly=off" {
			return "", nil, fmt.Errorf("mounted for writing while %s", props[d])
		}
		mounted++
		return live(d), func() error { zmu.Lock(); mounted--; zmu.Unlock(); return nil }, nil
	}
	bkTarSnapDir = func(_ *Server, d, n string) (string, func(), error) {
		if _, err := os.Stat(snapDir(d, n)); err != nil {
			return "", nil, err
		}
		return snapDir(d, n), func() {}, nil
	}
	old := f.Handle
	f.Handle = func(line, stdin string) (string, error, bool) {
		zmu.Lock()
		defer zmu.Unlock()
		fl := strings.Fields(line)
		last := fl[len(fl)-1]
		switch {
		case strings.HasPrefix(line, "zfs list -H -o name tank/keelbackup"):
			if ds[last] {
				return last + "\n", nil, true
			}
			return "", fmt.Errorf("does not exist"), true
		case strings.HasPrefix(line, "zfs create -o encryption=aes-256-gcm"):
			ds[last] = true
			return "", nil, true
		case strings.HasPrefix(line, "zfs create -o mountpoint=legacy"):
			ds[last], created, props[last] = true, line, "readonly=on"
			os.MkdirAll(live(last), 0o700)
			return "", nil, true
		case strings.HasPrefix(line, "zfs get -H -o value keystatus"):
			return "available\n", nil, true
		case strings.HasPrefix(line, "zfs get -H -p -o value available"):
			return fmt.Sprint(int64(100) << 30), nil, true
		case strings.HasPrefix(line, "zfs set readonly="):
			props[last] = fl[2]
			return "", nil, true
		case strings.HasPrefix(line, "zfs list -H -p -t snapshot") && strings.Contains(line, "keelbackup"):
			var b strings.Builder
			for i, n := range snaps[last] {
				fmt.Fprintf(&b, "%s@%s\t%d\t100\n", last, n, i+1)
			}
			return b.String(), nil, true
		case strings.HasPrefix(line, "zfs list -H -p -o used tank/keelbackup"):
			return "4096\n", nil, true
		case strings.HasPrefix(line, "zfs snapshot tank/keelbackup/"):
			d, n, _ := strings.Cut(last, "@")
			if mounted != 0 || props[d] != "readonly=on" {
				return "", fmt.Errorf("snapshot while mounted (%d) or %s", mounted, props[d]), true
			}
			snaps[d] = append(snaps[d], n)
			return "", os.CopyFS(snapDir(d, n), os.DirFS(live(d))), true
		case strings.HasPrefix(line, "zfs rollback tank/keelbackup/"):
			d, n, _ := strings.Cut(last, "@")
			os.RemoveAll(live(d))
			return "", os.CopyFS(live(d), os.DirFS(snapDir(d, n))), true
		case strings.HasPrefix(line, "zfs destroy -r tank/keelbackup/"):
			if d, n, ok := strings.Cut(last, "@"); ok {
				snaps[d] = deleteStr(snaps[d], n)
				os.RemoveAll(snapDir(d, n))
			} else {
				delete(ds, last)
				delete(snaps, last)
				os.RemoveAll(live(last))
			}
			return "", nil, true
		}
		return old(line, stdin)
	}

	c, m := do(t, ts, "POST", "/v1/backups", `{"token":"`+token+`"}`)
	if c != 200 || m["kind"] != "webapp" || m["label"] != "業務システム" {
		t.Fatalf("add %d %v", c, m)
	}
	name := m["name"].(string)
	d := "tank/keelbackup/" + name
	fetch := func() map[string]any {
		t.Helper()
		if c, m := do(t, ts, "POST", "/v1/backups/"+name+"/fetch", ``); c != 200 {
			t.Fatal(c, m)
		}
		_, m := do(t, ts, "GET", "/v1/backups", ``)
		return m["sources"].([]any)[0].(map[string]any)
	}
	want := func(n string, files map[string]string) {
		t.Helper()
		got := tree(t, snapDir(d, n))
		delete(got, bkManifest)
		if fmt.Sprint(got) != fmt.Sprint(files) {
			t.Errorf("snapshot %s holds %v, want %v", n, got, files)
		}
	}
	copyOf := func(m map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range m {
			out[k] = v
		}
		return out
	}

	// the first fetch fails half-way (no manifest): no dataset is left
	src.cut = true
	if l := fetch(); !strings.Contains(fmt.Sprint(l["error"]), "without its manifest") || ds[d] || len(src.dones) != 0 {
		t.Errorf("cut first fetch: %v, dataset %v, dones %v", l["error"], ds[d], src.dones)
	}
	src.cut = false

	// a good one: the files, root's modes, read-only, a snapshot under the source's name
	day1 := copyOf(src.files)
	l := fetch()
	if l["error"] != nil || l["last_snap"] != "app-d-2026-12-06" || l["stream"] != "tar" || len(src.dones) != 1 || int(l["last_bytes"].(float64)) != src.sentLen {
		t.Fatalf("first: %v (sent %d), dones %v", l, src.sentLen, src.dones)
	}
	want("app-d-2026-12-06", day1)
	tree(t, live(d), true)
	if !strings.Contains(created, "exec=off") || !strings.Contains(created, "setuid=off") || props[d] != "readonly=on" || mounted != 0 {
		t.Errorf("create %q, %s, mounted %d", created, props[d], mounted)
	}
	// nothing new: not asked for again
	fetch()
	if len(src.sends) != 2 {
		t.Errorf("fetched without news: %v", src.sends)
	}

	// the next day: one block of the database changed, one file gone, one new; whole, no from=
	src.snap = "app-d-2026-12-07"
	src.files["data/app.db"] = big[:bkTarChunk] + "X" + big[bkTarChunk+1:len(big)-5]
	delete(src.files, "data/files/2026/b.txt")
	src.files["data/files/2027/c.txt"] = "sea"
	day2 := copyOf(src.files)
	if l := fetch(); l["error"] != nil || src.sends[len(src.sends)-1] != "to=app-d-2026-12-07" {
		t.Fatalf("second: %v %v", l, src.sends)
	}
	want("app-d-2026-12-06", day1)
	want("app-d-2026-12-07", day2)
	if _, err := os.Stat(filepath.Join(live(d), "data/files/2026")); err != nil {
		t.Errorf("a directory with files left went: %v", err)
	}
	// only the blocks that differ are written (a snapshot costs what changed, not the whole)
	root, _ := os.OpenRoot(t.TempDir())
	defer root.Close()
	for _, x := range []struct {
		body  string
		wrote int64
	}{{big, int64(len(big))}, {big, 0}, {src.files["data/app.db"], bkTarChunk}, {big[:10], 0}} {
		sum, w, err := bkWriteFile(t.Context(), root, "f", strings.NewReader(x.body), int64(len(x.body)))
		h := sha256.Sum256([]byte(x.body))
		b, _ := root.ReadFile("f")
		if err != nil || w != x.wrote || sum != hex.EncodeToString(h[:]) || string(b) != x.body {
			t.Errorf("write %d bytes: wrote %d (want %d), %v", len(x.body), w, x.wrote, err)
		}
	}

	// failures: nothing of them stays, the copy is the last good one, the source is not told
	bad := func(what, wantErr string, set, unset func()) {
		t.Helper()
		src.snap = "app-d-2026-12-08"
		src.files["data/files/2027/c.txt"] = "changed"
		src.files["data/new.txt"] = "new"
		set()
		l := fetch()
		unset()
		if !strings.Contains(fmt.Sprint(l["error"]), wantErr) {
			t.Errorf("%s: error %v", what, l["error"])
		}
		got := tree(t, live(d))
		delete(got, bkManifest)
		if fmt.Sprint(got) != fmt.Sprint(day2) || len(snaps[d]) != 2 || props[d] != "readonly=on" || mounted != 0 || len(src.dones) != 2 {
			t.Errorf("%s: left %v, snapshots %v, %s, mounted %d, dones %v", what, got, snaps[d], props[d], mounted, src.dones)
		}
		if a := s.backupAlerts(); len(a) != 1 || a[0].Code != "backup_failed" {
			t.Errorf("%s: alerts %+v", what, a)
		}
	}
	bad("cut", "without its manifest", func() { src.cut = true }, func() { src.cut = false })
	bad("sha256", "sha256", func() { src.badSum = "data/app.db" }, func() { src.badSum = "" })
	bad("dotdot", `"../x"`, func() { src.evil = "dotdot" }, func() { src.evil = "" })
	bad("link", "neither a file nor a directory", func() { src.evil = "link" }, func() { src.evil = "" })
	bad("unlisted", "does not name", func() { src.extra = true }, func() { src.extra = false })
	if _, err := os.Stat(filepath.Join(base, "x")); err == nil {
		t.Errorf("../x was written")
	}
	// the size limit of the source
	if c, _ := do(t, ts, "PUT", "/v1/backups/"+name, `{"max_gib":0}`); c != 400 {
		t.Errorf("max_gib 0: %d", c)
	}
	st := s.State()
	if b := st.backupSource(name); b.Stream != "tar" || b.maxBytes() != DefaultBackupMaxGiB<<30 {
		t.Errorf("source %+v", b)
	}
	if err := bkUnpack(t.Context(), t.TempDir(), srcTarOf(map[string]string{"a": "12345"}), "s", 4, -1); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("over the limit: %v", err)
	}
	if err := bkUnpack(t.Context(), t.TempDir(), srcTarOf(map[string]string{"a": "12345"}), "s", 1<<20, bkTarReserve+2); err == nil || !strings.Contains(err.Error(), "not enough room") {
		t.Errorf("pool full: %v", err)
	}

	// the third day is good again
	day3 := copyOf(src.files)
	if l := fetch(); l["error"] != nil || len(snaps[d]) != 3 {
		t.Fatalf("third: %v %v", l, snaps[d])
	}
	want("app-d-2026-12-08", day3)

	// taking a copy out: the tar of a day, the source's layout (manifest last); only through
	// something that says it streams
	get := func(q string, stream bool) (*http.Response, []byte) {
		req, _ := http.NewRequest("GET", ts.URL+"/v1/backups/"+name+"/download?"+q, nil)
		if stream {
			req.Header.Set(StreamHeader, "1")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}
	if r, _ := get("snap=app-d-2026-12-06", false); r.StatusCode != 400 {
		t.Errorf("download through a buffering keel: %d", r.StatusCode)
	}
	if r, b := get("snap=app-d-2026-12-06&probe=1", true); r.StatusCode != 200 || !strings.Contains(string(b), `"ok":true`) {
		t.Errorf("probe: %d %s", r.StatusCode, b)
	}
	if r, _ := get("snap=nope", true); r.StatusCode != 404 {
		t.Errorf("no such copy: %d", r.StatusCode)
	}
	r, b := get("snap=app-d-2026-12-06", true)
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "application/x-tar" || !strings.Contains(r.Header.Get("Content-Disposition"), name+"-app-d-2026-12-06.tar") {
		t.Fatalf("download: %d %v", r.StatusCode, r.Header)
	}
	out := t.TempDir()
	if err := bkUnpack(t.Context(), out, bytes.NewReader(b), "app-d-2026-12-06", 1<<30, -1); err != nil {
		t.Fatalf("the downloaded tar does not check: %v", err)
	}
	got := tree(t, out, true)
	delete(got, bkManifest)
	if fmt.Sprint(got) != fmt.Sprint(day1) {
		t.Errorf("downloaded %v", got)
	}
}

// srcTarOf is a source's tar of these files, for snapshot "s".
func srcTarOf(files map[string]string) io.Reader {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	var l []map[string]any
	for n, body := range files {
		tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: n, Size: int64(len(body)), Mode: 0o644})
		io.WriteString(tw, body)
		sum := sha256.Sum256([]byte(body))
		l = append(l, map[string]any{"path": n, "size": len(body), "sha256": hex.EncodeToString(sum[:])})
	}
	mb, _ := json.Marshal(map[string]any{"format": 1, "snapshot": "s", "files": l})
	tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: bkManifest, Size: int64(len(mb)), Mode: 0o644})
	tw.Write(mb)
	tw.Close()
	return &buf
}
