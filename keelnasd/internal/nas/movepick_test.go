package nas

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http/httptest"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The mode-2 tests: the source's files are a real directory (its snapshots are copies made of
// hard links, so an untouched file has the same ctime in both, a replaced one does not), tar
// is a Go stand-in on both sides (bsdtar is the real thing, move2_real_test.go), zfs diff
// answers what the test says.

type pickFake struct {
	mu      sync.Mutex
	owners  map[string]string // source path -> owner name in the stream (default: ghost)
	breakAt string            // the next stream stops halfway through this file
	calls   []string          // tar -c on the source: "GET p" / "POST p1,p2,…"
	events  []string          // on the target, in order
	rec     map[string]string // target path -> uname:uid:gname:gid[+acl] as unpacked
	diff    string            // zfs diff -H -F's answer, {mp} = the source's mountpoint
}

func (pf *pickFake) lastCalls(from int) []string {
	pf.mu.Lock()
	defer pf.mu.Unlock()
	return slices.Clone(pf.calls[from:])
}

// linkCopy makes dst a copy of src of hard links (directories made, links made again).
func linkCopy(t *testing.T, src, dst string) {
	t.Helper()
	var dirs []string
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == ".zfs" {
			return filepath.SkipDir
		}
		to := filepath.Join(dst, rel)
		fi, _ := os.Lstat(p)
		switch {
		case d.IsDir():
			dirs = append(dirs, rel)
			return os.MkdirAll(to, fi.Mode().Perm())
		case fi.Mode()&os.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			return os.Symlink(l, to)
		default:
			return os.Link(p, to)
		}
	})
	if err != nil {
		t.Error(err)
	}
	for _, d := range dirs {
		fi, _ := os.Stat(filepath.Join(src, d))
		os.Chtimes(filepath.Join(dst, d), fi.ModTime(), fi.ModTime())
	}
}

func writeFile(t *testing.T, root, rel string, n int, seed byte) {
	t.Helper()
	p := filepath.Join(root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	b := bytes.Repeat([]byte{seed}, n)
	// a new inode every time (what is in a snapshot stays as it was)
	if err := os.WriteFile(p+".new", b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p+".new", p); err != nil {
		t.Fatal(err)
	}
}

// fakeTar puts Go stand-ins for tar -c (source) and tar -x (target) in place.
func fakeTar(t *testing.T, pf *pickFake) {
	oldC, oldX, oldW := mvTarC, mvTarX, mvRetryWait
	t.Cleanup(func() { mvTarC, mvTarX, mvRetryWait = oldC, oldX, oldW })
	mvRetryWait = 0
	oldCt := mvCtime
	t.Cleanup(func() { mvCtime = oldCt })
	// the inode stands for the ctime: the fake snapshots are hard links, whose ctime moves with
	// the live name (a replaced file is a new inode, an untouched one is the same)
	mvCtime = func(fi fs.FileInfo) int64 { return int64(fi.Sys().(*syscall.Stat_t).Ino) }
	mvTarC = func(_ context.Context, dir string, recurse bool, paths []string) (io.ReadCloser, error) {
		pf.mu.Lock()
		defer pf.mu.Unlock()
		if recurse {
			pf.calls = append(pf.calls, "GET "+strings.Join(paths, ","))
		} else {
			pf.calls = append(pf.calls, "POST "+strings.Join(paths, ","))
		}
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		broke := false
		add := func(rel string) error {
			p := filepath.Join(dir, rel)
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			link := ""
			if fi.Mode()&os.ModeSymlink != 0 {
				link, _ = os.Readlink(p)
			}
			h, err := tar.FileInfoHeader(fi, link)
			if err != nil {
				return err
			}
			h.Name = "./" + rel
			if fi.IsDir() {
				h.Name += "/"
			}
			h.Uname, h.Gname = "ghost", "staff"
			if o := pf.owners[rel]; o != "" {
				h.Uname = o
			}
			h.Uid, h.Gid = 4242, 4242
			h.PAXRecords = map[string]string{"SCHILY.acl.ace": "owner@:rwxp--aARWcCos:-------:allow"}
			h.Format = tar.FormatPAX
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			if fi.Mode().IsRegular() {
				b, _ := os.ReadFile(p)
				if rel == pf.breakAt {
					pf.breakAt = ""
					tw.Write(b[:100])
					broke = true
					return io.EOF
				}
				tw.Write(b)
			}
			return nil
		}
		for _, x := range paths {
			if !recurse {
				if err := add(x); err != nil {
					break
				}
				continue
			}
			err := filepath.WalkDir(filepath.Join(dir, x), func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				rel, _ := filepath.Rel(dir, p)
				return add(rel)
			})
			if err != nil {
				break
			}
		}
		if broke {
			return &brokenTar{bytes.NewReader(buf.Bytes())}, nil
		}
		tw.Close()
		return io.NopCloser(bytes.NewReader(buf.Bytes())), nil
	}
	mvTarX = func(_ context.Context, dir string, stream io.Reader) error {
		pf.mu.Lock()
		pf.events = append(pf.events, "tar -x")
		pf.mu.Unlock()
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
		tr := tar.NewReader(stream)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			name := strings.TrimSuffix(h.Name, "/")
			if d := pathpkg.Dir(name); d != "." {
				root.MkdirAll(d, 0o755)
			}
			switch h.Typeflag {
			case tar.TypeDir:
				if err := root.MkdirAll(name, 0o755); err != nil {
					return err
				}
				root.Chmod(name, h.FileInfo().Mode().Perm())
			case tar.TypeReg:
				f, err := root.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
				if err != nil {
					return err
				}
				_, err = io.Copy(f, tr)
				f.Close()
				if err != nil {
					return err
				}
				root.Chmod(name, h.FileInfo().Mode().Perm())
				root.Chtimes(name, h.ModTime, h.ModTime)
			case tar.TypeSymlink:
				root.Remove(name)
				if err := root.Symlink(h.Linkname, name); err != nil {
					return err
				}
			}
			acl := ""
			if h.PAXRecords["SCHILY.acl.ace"] != "" {
				acl = "+acl"
			}
			pf.mu.Lock()
			pf.rec[name] = fmt.Sprintf("%s:%d:%s:%d%s", h.Uname, h.Uid, h.Gname, h.Gid, acl)
			pf.mu.Unlock()
		}
	}
}

type brokenTar struct{ io.Reader }

func (b *brokenTar) Close() error { return errors.New("tar -c: cut on purpose") }

// manifest: path, kind, size and sha256 of everything below root/rel (rel too).
func manifest(t *testing.T, root string, rels ...string) string {
	t.Helper()
	var l []string
	for _, rel := range rels {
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
				l = append(l, fmt.Sprintf("%s %d %s", r, len(b), hex.EncodeToString(sum[:8])))
			}
			return nil
		})
	}
	sort.Strings(l)
	return strings.Join(l, "\n")
}

func TestMovePickFlow(t *testing.T) {
	ss, sz, sts := moveSource(t)
	_, line := newToken(t, sts, `{"host":"127.0.0.1"}`)
	src := srcOf(t, line)
	ds, dz, dts, _ := moveTarget(t)
	pf := &pickFake{owners: map[string]string{"photos/2020/a.jpg": "alice"}, rec: map[string]string{}}
	fakeTar(t, pf)
	gate := make(chan struct{})
	mvSizesGate = gate
	t.Cleanup(func() { mvSizesGate = nil })

	// the source's files
	smp := t.TempDir()
	sizes := map[string]int{"photos/2020/a.jpg": 1000, "photos/2020/b.jpg": 5000, "photos/2021/c.jpg": 300, "photos/2021/old.jpg": 200,
		"photos/deep/x/y/z/d.txt": 50, "docs/r.txt": 70, "movies/m.mkv": 900, "movies/clips/c1.mp4": 400, "movies/other.mkv": 10}
	for p, n := range sizes {
		writeFile(t, smp, p, n, byte(len(p)))
	}
	os.Symlink("/etc", filepath.Join(smp, "link-out"))
	os.Symlink("../../", filepath.Join(smp, "photos/escape"))
	sz.w.mu.Lock()
	sz.w.mps["tank/shares/docs"] = smp
	orig := sz.w.extra
	sz.w.extra = func(line string, a []string) (string, error, bool) {
		if strings.HasPrefix(line, "zfs diff -H -F tank/shares/docs@") {
			pf.mu.Lock()
			defer pf.mu.Unlock()
			return strings.ReplaceAll(pf.diff, "{mp}", smp), nil, true
		}
		out, err, ok := orig(line, a)
		switch {
		case err == nil && strings.HasPrefix(line, "zfs snapshot -o keelnas:move="):
			_, n, _ := strings.Cut(a[4], "@")
			linkCopy(t, smp, filepath.Join(smp, ".zfs/snapshot", n))
		case err == nil && strings.HasPrefix(line, "zfs destroy tank/shares/docs@keelmove-"):
			_, n, _ := strings.Cut(a[len(a)-1], "@")
			os.RemoveAll(filepath.Join(smp, ".zfs/snapshot", n))
		}
		return out, err, ok
	}
	sz.w.mu.Unlock()

	// the target: share files (alice, carol) on a real directory
	for _, r := range [][3]string{
		{"POST", "/v1/users", `{"name":"alice","password":"pw"}`},
		{"POST", "/v1/users", `{"name":"carol","password":"pw"}`},
		{"POST", "/v1/shares", `{"name":"files","pool":"tank","rw":["alice","carol"]}`},
	} {
		if c, m := do(t, dts, r[0], r[1], r[2]); c != 200 {
			t.Fatalf("%s: %d %v", r[1], c, m)
		}
	}
	dmp := t.TempDir()
	dz.w.mu.Lock()
	dz.w.mps["tank/shares/files"] = dmp
	dorig := dz.w.extra
	dz.w.extra = func(line string, a []string) (string, error, bool) {
		if strings.HasPrefix(line, "zfs snapshot -o keelnas:class=manual tank/shares/files@") {
			_, err := os.Lstat(filepath.Join(dmp, "docs/r.txt"))
			pf.mu.Lock()
			pf.events = append(pf.events, fmt.Sprintf("target snapshot (r.txt there: %v)", err == nil))
			pf.mu.Unlock()
			_, n, _ := strings.Cut(a[len(a)-1], "@")
			dz.addSnap("tank/shares/files", n, "manual")
			return "", nil, true
		}
		return dorig(line, a)
	}
	dz.w.mu.Unlock()

	// a mode-2 task: the source snapshot is made, counting starts (held by the gate)
	c, m := do(t, dts, "POST", "/v1/moves/pick", `{"token":"`+line+`","dataset":"tank/shares/docs"}`)
	if c != 200 {
		t.Fatalf("pick %d %v", c, m)
	}
	mv := m["move"].(map[string]any)
	id := mv["id"].(string)
	snap := mv["pick"].(map[string]any)["snap"].(string)
	if mv["state"] != "selecting" || !strings.HasPrefix(snap, "keelmove-"+id+"-") || m["tree"].(map[string]any)["counting"] != true {
		t.Fatalf("pick %v", m)
	}
	if fmt.Sprint(m["tree"]) == "" || strings.Contains(fmt.Sprint(m["tree"]), ".zfs") {
		t.Errorf("tree %v", m["tree"])
	}
	if c, m := do(t, sts, "GET", "/v1/jobs", ``); c != 200 || !strings.Contains(fmt.Sprint(m), "kind:sizes") {
		t.Errorf("no sizes job: %v", m)
	}
	body := `{"paths":["photos","docs/r.txt","photos/2020"],"share":"files","owner":"carol"}`
	p := pickPlanOf(t, dts, id, body)
	if p.OK || !p.Counting || !hasProblem(p, "counting") {
		t.Fatalf("plan while counting %+v", p)
	}
	if c, m := do(t, dts, "POST", "/v1/moves/"+id+"/start", body); c != 409 || !strings.Contains(m["error"].(string), "counting") {
		t.Fatalf("start while counting %d %v", c, m)
	}
	close(gate)
	var top map[string]any
	for i := 0; i < 300; i++ {
		_, top = do(t, dts, "GET", "/v1/moves/"+id+"/tree", ``)
		if top["counting"] == false {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if top["counting"] != false {
		t.Fatalf("still counting: %v", top)
	}
	photosSize := int64(1000 + 5000 + 300 + 200 + 50 + len("../../"))
	ent := func(m map[string]any, name string) map[string]any {
		for _, e := range m["entries"].([]any) {
			if e.(map[string]any)["name"] == name {
				return e.(map[string]any)
			}
		}
		t.Fatalf("no %s in %v", name, m)
		return nil
	}
	if e := ent(top, "photos"); int64(e["tree_size"].(float64)) != photosSize || e["tree_files"].(float64) != 6 {
		t.Errorf("photos %v", e)
	}
	if e := ent(top, "link-out"); e["link"] != true || e["tree_size"] != nil {
		t.Errorf("link-out %v", e)
	}
	// counted on demand below the third level
	_, deep := do(t, dts, "GET", "/v1/moves/"+id+"/tree?path=photos/deep/x/y", ``)
	if e := ent(deep, "z"); e["tree_size"].(float64) != 50 || e["tree_files"].(float64) != 1 {
		t.Errorf("deep %v", deep)
	}
	key := "tank/shares/docs@" + snap
	if b, _ := ss.Sys.ReadFile(ss.sizesPath()); !strings.Contains(string(b), key) {
		t.Errorf("sizes not kept: %s", b)
	}

	// path checks on the source's calls
	ctx := context.Background()
	q := func(call string, kv ...string) string {
		v := url.Values{"ds": {"tank/shares/docs"}, "snap": {snap}}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return "/backup/v1/" + call + "?" + v.Encode()
	}
	for _, x := range []struct{ method, path, want string }{
		{"GET", q("tree", "path", "../x"), "400"},
		{"GET", q("tree", "path", "/etc"), "400"},
		{"GET", q("tree", "path", "link-out"), "400"},
		{"GET", q("tree", "path", "photos/escape"), "400"},
		{"GET", q("tree", "path", ".zfs"), "400"},
		{"GET", q("list", "path", "photos/escape/x"), "400"},
		{"GET", q("list", "path", "link-out/passwd"), "400"},
		{"GET", q("list", "path", "nope"), "404"},
		{"GET", q("tar", "path", "../../etc"), "400"},
		{"GET", q("tar", "path", "link-out/passwd"), "400"},
		{"GET", q("tree", "snap", "keelnas-20261101-000000"), "403"},
		{"GET", q("changes", "sel", "../x"), "400"},
	} {
		if err := mvCall(ctx, src, x.method, x.path, nil, nil); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s %s: %v, want %s", x.method, x.path, err, x.want)
		}
	}
	if err := mvCall(ctx, src, "POST", q("tar"), map[string]any{"paths": []string{"photos/2020/a.jpg", "../../etc/passwd"}}, nil); err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("POST tar with ..: %v", err)
	}
	if err := mvCall(ctx, src, "POST", q("tar"), map[string]any{"trees": []string{"photos/escape/etc"}}, nil); err == nil || !strings.Contains(err.Error(), "400") {
		t.Errorf("POST tar through a link: %v", err)
	}
	// the list: streamed, P first, the link listed (not followed), the end line
	resp, err := bkRequest(ctx, src, "GET", q("list", "path", "photos"), nil)
	if err != nil {
		t.Fatal(err)
	}
	lb, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	lines := strings.Split(strings.TrimSpace(string(lb)), "\n")
	if !strings.HasPrefix(lines[0], `{"path":"photos","type":"dir"`) || !strings.Contains(string(lb), `{"path":"photos/2020/b.jpg","type":"file","size":5000`) ||
		!strings.Contains(string(lb), `"path":"photos/escape","type":"link"`) || lines[len(lines)-1] != fmt.Sprintf(`{"end":true,"entries":%d}`, len(lines)-1) {
		t.Errorf("list:\n%s", lb)
	}

	// space: refused, says what is missing
	dz.w.mu.Lock()
	dz.free = 100
	dz.w.mu.Unlock()
	p = pickPlanOf(t, dts, id, body)
	if p.OK || !hasProblem(p, "space") || p.Selected != photosSize+70 || p.Need != needPick(p.Selected) || len(p.Items) != 2 {
		t.Fatalf("plan without space %+v", p)
	}
	if c, m := do(t, dts, "POST", "/v1/moves/"+id+"/start", body); c != 409 || !strings.Contains(m["error"].(string), "not enough space") {
		t.Fatalf("start without space %d %v", c, m)
	}
	dz.w.mu.Lock()
	dz.free = 1 << 30
	dz.w.mu.Unlock()
	if p = pickPlanOf(t, dts, id, body); !p.OK || p.Target != "tank/shares/files" || p.NewShare || p.Owner != "carol" {
		t.Fatalf("plan %+v", p)
	}

	// start: photos breaks halfway through b.jpg, goes on from the list
	pf.mu.Lock()
	pf.breakAt = "photos/2020/b.jpg"
	pf.mu.Unlock()
	c, m = do(t, dts, "POST", "/v1/moves/"+id+"/start", body)
	if c != 200 || m["state"] != "received" {
		t.Fatalf("start %d %v", c, m)
	}
	task := ds.mvGet(id)
	calls := pf.lastCalls(0)
	if len(calls) != 3 || calls[0] != "GET docs/r.txt" || calls[1] != "GET photos" || !strings.HasPrefix(calls[2], "POST ") {
		t.Fatalf("tar calls %q", calls)
	}
	asked := strings.Split(strings.TrimPrefix(calls[2], "POST "), ",")
	if !slices.Contains(asked, "photos/2020/b.jpg") || !slices.Contains(asked, "photos/2021/c.jpg") || !slices.Contains(asked, "photos/escape") ||
		slices.Contains(asked, "photos") || slices.Contains(asked, "photos/2020") {
		t.Errorf("resumed with %q", asked)
	}
	if it := task.Pick.Items[1]; it.Path != "photos" || it.Resumed != 1 || it.Asked != len(asked) || !it.Done {
		t.Errorf("item %+v", it)
	}
	if !task.Pick.Check.OK || len(task.Pick.Check.Items) != 2 || task.Pick.Check.Items[1].SrcFiles != 6 {
		t.Errorf("check %+v", task.Pick.Check)
	}
	// the bytes: what of the selection is here, not the streams (the broken one, tar's headers)
	if task.Bytes != task.Estimate || task.Estimate != photosSize+70 || task.Pick.Items[1].Bytes != photosSize || task.Pick.RerunBytes != 0 {
		t.Errorf("bytes %d of %d, photos %d", task.Bytes, task.Estimate, task.Pick.Items[1].Bytes)
	}
	snapDir := filepath.Join(smp, ".zfs/snapshot", snap)
	if a, b := manifest(t, snapDir, "photos", "docs"), manifest(t, dmp, "photos", "docs"); a != b {
		t.Errorf("source\n%s\ntarget\n%s", a, b)
	}
	// owners by name, else the fallback; groups unknown here: keelnas; the ACL record kept
	pf.mu.Lock()
	ra, rc := pf.rec["photos/2020/a.jpg"], pf.rec["photos/2021/c.jpg"]
	pf.mu.Unlock()
	if ra != "alice:2001:keelnas:2000+acl" || rc != "carol:2002:keelnas:2000+acl" {
		t.Errorf("owners %s %s", ra, rc)
	}

	// the check finds what is wrong here; resend fixes it. Files that are only here (the folder
	// was here before) are counted apart and no problem.
	os.Remove(filepath.Join(dmp, "photos/2021/c.jpg"))
	os.WriteFile(filepath.Join(dmp, "photos/2021/stray"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(dmp, "photos/mine/sub"), 0o755)
	os.WriteFile(filepath.Join(dmp, "photos/mine/sub/a.txt"), []byte("abc"), 0o644)
	os.WriteFile(filepath.Join(dmp, "photos/mine/b.txt"), []byte("de"), 0o644)
	c, m = do(t, dts, "POST", "/v1/moves/"+id+"/check", ``)
	ck := ds.mvGet(id).Pick.Check
	if c != 200 || ck.OK || ck.Items[1].Problems != 1 || len(ck.Items[1].First) != 1 || ck.Items[1].First[0].Code != "check.missing" ||
		fmt.Sprint(ck.Items[1].First[0].Args) != "[photos/2021/c.jpg]" || ck.Items[1].First[0].Text != "missing here: photos/2021/c.jpg" {
		t.Fatalf("check %d %+v", c, ck)
	}
	if x := ck.Items[1]; x.HereOnly != 3 || x.HereOnlyBytes != 6 || fmt.Sprint(slices.Sorted(slices.Values(x.HereOnlyFirst))) != "[photos/2021/stray photos/mine/]" || x.DstFiles != 5 {
		t.Errorf("here only %+v", x)
	}
	n := len(pf.lastCalls(0))
	if c, m := do(t, dts, "POST", "/v1/moves/"+id+"/resend", `{"path":"photos"}`); c != 200 || m["state"] != "received" {
		t.Fatalf("resend %d %v", c, m)
	}
	if calls := pf.lastCalls(n); fmt.Sprint(calls) != "[POST photos/2021/c.jpg]" || !ds.mvGet(id).Pick.Check.OK || ds.mvGet(id).Pick.Check.Items[1].HereOnly != 3 {
		t.Errorf("resend asked %q, check %+v", calls, ds.mvGet(id).Pick.Check)
	}
	if task := ds.mvGet(id); task.Bytes != task.Estimate {
		t.Errorf("after resend: bytes %d of %d", task.Bytes, task.Estimate)
	}
	// the source's move snapshot: what it holds there, in the task's view (cached)
	c, m = do(t, dts, "GET", "/v1/moves/"+id, ``)
	if sn, _ := m["source_snaps"].(map[string]any); c != 200 || sn == nil || sn["used"] != float64(100) || sn["count"] != float64(1) || sn["error"] != nil {
		t.Errorf("source snaps %d %v", c, m["source_snaps"])
	}

	// changes on the source
	writeFile(t, smp, "photos/2020/new.jpg", 11, 1)
	writeFile(t, smp, "photos/2020/sp ace.jpg", 12, 2)
	writeFile(t, smp, "photos/2021/c.jpg", 333, 3)
	os.Remove(filepath.Join(smp, "docs/r.txt"))
	os.Rename(filepath.Join(smp, "photos/2020/b.jpg"), filepath.Join(smp, "photos/2020/b2.jpg"))
	os.Rename(filepath.Join(smp, "photos/deep"), filepath.Join(smp, "movies/deep"))
	os.Rename(filepath.Join(smp, "movies/clips"), filepath.Join(smp, "photos/clips"))
	os.Rename(filepath.Join(smp, "movies/m.mkv"), filepath.Join(smp, "photos/m.mkv"))
	writeFile(t, smp, "photos/2020/a.jpg", 1000, byte(len("photos/2020/a.jpg"))) // same content, new inode,
	os.Chmod(filepath.Join(smp, "photos/2020/a.jpg"), 0o600)                     // then chmod only
	pf.mu.Lock()
	pf.diff = strings.Join([]string{
		"+\tF\t{mp}/photos/2020/new.jpg",
		"+\tF\t{mp}/photos/2020/sp\\0040ace.jpg",
		"M\tF\t{mp}/photos/2021/c.jpg",
		"-\tF\t{mp}/docs/r.txt",
		"R\tF\t{mp}/photos/2020/b.jpg\t{mp}/photos/2020/b2.jpg",
		"R\t/\t{mp}/photos/deep\t{mp}/movies/deep",
		"R\t/\t{mp}/movies/clips\t{mp}/photos/clips",
		"R\tF\t{mp}/movies/m.mkv\t{mp}/photos/m.mkv",
		"M\tF\t{mp}/photos/2020/a.jpg",
		"M\tF\t{mp}/photos/2021/old.jpg", // only read (atime=on): same ctime, dropped
		"M\tF\t{mp}/movies/other.mkv",    // not picked
		"M\t/\t{mp}/",
	}, "\n") + "\n"
	pf.mu.Unlock()
	c, m = do(t, dts, "GET", "/v1/moves/"+id+"/changes", ``)
	if c != 200 || m["same"] != false {
		t.Fatalf("changes %d %v", c, m)
	}
	ch := ds.mvGet(id).Pick.Changes
	paths := func(cl mvChangeClass) string {
		var l []string
		for _, e := range cl.Entries {
			x := e.Path
			if e.Tree {
				x += "/*"
			}
			if e.Now != "" {
				x += "->" + e.Now
			}
			l = append(l, x)
		}
		return strings.Join(l, " ")
	}
	if got := paths(ch.Added); got != "photos/2020/b2.jpg photos/2020/new.jpg photos/2020/sp ace.jpg photos/clips/* photos/m.mkv" {
		t.Errorf("added %s", got)
	}
	if got := paths(ch.Modified); got != "photos/2020/a.jpg photos/2021/c.jpg" {
		t.Errorf("modified %s", got)
	}
	if got := paths(ch.Deleted); got != "docs/r.txt photos/2020/b.jpg" {
		t.Errorf("deleted %s", got)
	}
	if got := paths(ch.MovedOut); got != "photos/deep->movies/deep" || ch.MovedOut.Bytes != 50 {
		t.Errorf("moved out %s %d", got, ch.MovedOut.Bytes)
	}
	if ch.Dropped != 1 || ch.Added.Bytes != 5000+11+12+400+900 || ch.Modified.Count != 2 {
		t.Errorf("dropped %d, added bytes %d", ch.Dropped, ch.Added.Bytes)
	}

	// 再跑一趟: new source snapshot, a snapshot here first, only the listed entries, deletes
	n = len(pf.lastCalls(0))
	pf.mu.Lock()
	pf.events = nil
	pf.mu.Unlock()
	c, m = do(t, dts, "POST", "/v1/moves/"+id+"/rerun", ``)
	if c != 200 || m["state"] != "received" {
		t.Fatalf("rerun %d %v", c, m)
	}
	task = ds.mvGet(id)
	calls = pf.lastCalls(n)
	if len(calls) != 1 {
		t.Fatalf("rerun tar calls %q", calls)
	}
	got := strings.Split(strings.TrimPrefix(calls[0], "POST "), ",")
	want := []string{"photos/2020/a.jpg", "photos/2020/b2.jpg", "photos/2020/new.jpg", "photos/2020/sp ace.jpg", "photos/2021/c.jpg", "photos/clips", "photos/clips/c1.mp4", "photos/m.mkv"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("rerun asked\n%q\nwant\n%q", got, want)
	}
	pf.mu.Lock()
	ev := slices.Clone(pf.events)
	pf.mu.Unlock()
	if len(ev) < 2 || ev[0] != "target snapshot (r.txt there: true)" || ev[1] != "tar -x" {
		t.Errorf("events %q", ev)
	}
	if task.Pick.Runs != 1 || task.Pick.Snap == snap || task.Pick.Rerun != nil || len(task.Pick.Snapshots) != 1 || !task.Pick.Check.OK {
		t.Errorf("after rerun %+v", task.Pick)
	}
	for _, p := range []string{"docs/r.txt", "photos/2020/b.jpg", "photos/deep"} {
		if _, err := os.Lstat(filepath.Join(dmp, p)); err == nil {
			t.Errorf("%s still here", p)
		}
	}
	// what is only here survives the rerun (changes did not name it), and stays apart in the check
	for _, p := range []string{"photos/2021/stray", "photos/mine/sub/a.txt", "photos/mine/b.txt"} {
		if _, err := os.Lstat(filepath.Join(dmp, p)); err != nil {
			t.Errorf("%s gone after the rerun: %v", p, err)
		}
	}
	if x := task.Pick.Check.Items[1]; x.HereOnly != 3 || !x.OK {
		t.Errorf("check after rerun %+v", x)
	}
	// the rerun's bytes apart: the contents of the added and modified files; the first
	// transfer's bytes stay
	if task.Pick.RerunBytes != 5000+11+12+333+1000+400+900 || task.Bytes != task.Estimate {
		t.Errorf("rerun bytes %d, bytes %d of %d", task.Pick.RerunBytes, task.Bytes, task.Estimate)
	}
	os.Remove(filepath.Join(dmp, "photos/2021/stray"))
	os.RemoveAll(filepath.Join(dmp, "photos/mine"))
	if a, b := manifest(t, smp, "photos"), manifest(t, dmp, "photos"); a != b {
		t.Errorf("after rerun: source\n%s\ntarget\n%s", a, b)
	}
	sz.w.mu.Lock()
	var keep []string
	for _, x := range sz.snaps["tank/shares/docs"] {
		if strings.HasPrefix(x.name, MovePrefix) {
			keep = append(keep, x.name)
		}
	}
	sz.w.mu.Unlock()
	if fmt.Sprint(keep) != "["+task.Pick.Snap+"]" {
		t.Errorf("source keeps %v", keep)
	}
	// nothing changed since: the same
	pf.mu.Lock()
	pf.diff = ""
	pf.mu.Unlock()
	if c, m := do(t, dts, "GET", "/v1/moves/"+id+"/changes", ``); c != 200 || m["same"] != true {
		t.Errorf("changes after rerun %d %v", c, m)
	}
	// 就这样: the source drops its snapshot and its sizes; the task stays as a record
	if c, m := do(t, dts, "POST", "/v1/moves/"+id+"/finish", ``); c != 200 || m["state"] != "done" {
		t.Fatalf("finish %d %v", c, m)
	}
	sz.w.mu.Lock()
	for _, x := range sz.snaps["tank/shares/docs"] {
		if strings.HasPrefix(x.name, MovePrefix) {
			t.Errorf("source kept %s", x.name)
		}
	}
	sz.w.mu.Unlock()
	ss.mvsz.mu.Lock()
	left := len(ss.mvsz.done)
	ss.mvsz.mu.Unlock()
	if left != 0 {
		t.Errorf("sizes of %d snapshots kept", left)
	}
	if c, _ := do(t, dts, "GET", "/v1/moves/"+id, ``); c != 200 {
		t.Errorf("record gone: %d", c)
	}
}

func pickPlanOf(t *testing.T, ts *httptest.Server, id, body string) pickPlan {
	t.Helper()
	c, m := do(t, ts, "POST", "/v1/moves/"+id+"/plan", body)
	if c != 200 {
		t.Fatalf("plan %d %v", c, m)
	}
	b, _ := json.Marshal(m)
	var p pickPlan
	json.Unmarshal(b, &p)
	return p
}

func hasProblem(p pickPlan, kind string) bool {
	return slices.ContainsFunc(p.Problems, func(x moveProblem) bool { return x.Kind == kind })
}

// tarOf builds a tar stream of these headers (regular files hold "xyz").
func tarOf(t *testing.T, hs ...*tar.Header) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, h := range hs {
		if h.Typeflag == tar.TypeReg {
			h.Size = 3
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("xyz"))
		}
	}
	tw.Close()
	return b.Bytes()
}

func TestMoveTarFilter(t *testing.T) {
	ru := tarRules{allowed: []string{"photos", "docs/r.txt"}, users: map[string]int{"alice": 2001}, groups: map[string]int{"keelnas": 2000, "staff": 3000},
		owner: "carol", ownerUID: 2002}
	reg := func(name string) *tar.Header { return &tar.Header{Name: name, Typeflag: tar.TypeReg} }
	for _, x := range []struct {
		name string
		h    *tar.Header
	}{
		{"dotdot", reg("photos/../../etc/passwd")},
		{"absolute", reg("/etc/passwd")},
		{"outside", reg("docs/other.txt")},
		{"sibling prefix", reg("photos2/x")},
		{"zfs", reg(".zfs/snapshot/x")},
		{"hard link out", &tar.Header{Name: "photos/l", Typeflag: tar.TypeLink, Linkname: "docs/secret"}},
		{"hard link up", &tar.Header{Name: "photos/l", Typeflag: tar.TypeLink, Linkname: "../x"}},
	} {
		var out bytes.Buffer
		if err := mvTarFilter(bytes.NewReader(tarOf(t, reg("photos/ok"), x.h)), &out, ru); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Errorf("%s: %v", x.name, err)
		}
	}
	in := tarOf(t,
		&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755},
		&tar.Header{Name: "./photos/", Typeflag: tar.TypeDir, Mode: 0o755, Uname: "alice", Gname: "staff"},
		&tar.Header{Name: "./photos/a", Typeflag: tar.TypeReg, Uname: "alice", Uid: 1, Gname: "wheel", Gid: 0, PAXRecords: map[string]string{"SCHILY.acl.ace": "owner@:rw:allow", "SCHILY.fflags": "uarch"}},
		&tar.Header{Name: "./photos/b", Typeflag: tar.TypeReg, Uname: "ghost", Uid: 2001},
		&tar.Header{Name: "./photos/dev", Typeflag: tar.TypeChar},
		&tar.Header{Name: "./photos/link", Typeflag: tar.TypeSymlink, Linkname: "/etc"},
		&tar.Header{Name: "./photos/hard", Typeflag: tar.TypeLink, Linkname: "./photos/a"},
		&tar.Header{Name: "docs/r.txt", Typeflag: tar.TypeReg},
	)
	var out bytes.Buffer
	if err := mvTarFilter(bytes.NewReader(in), &out, ru); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&out)
	var got []string
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		got = append(got, fmt.Sprintf("%s %c %s:%d %s:%d %s %s %s", h.Name, h.Typeflag, h.Uname, h.Uid, h.Gname, h.Gid, h.Linkname, h.PAXRecords["SCHILY.acl.ace"], h.PAXRecords["SCHILY.fflags"]))
	}
	want := []string{
		"photos/ 5 alice:2001 staff:3000   ",
		"photos/a 0 alice:2001 keelnas:2000  owner@:rw:allow uarch",
		"photos/b 0 carol:2002 keelnas:2000   ",
		"photos/link 2 carol:2002 keelnas:2000 /etc  ",
		"photos/hard 1 carol:2002 keelnas:2000 photos/a  ",
		"docs/r.txt 0 carol:2002 keelnas:2000   ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// ACL records: names that are here get this side's number, others (and bare numbers) are
// left out and counted; owner@, group@, everyone@ and the unnamed POSIX entries stay.
func TestMoveTarFilterACL(t *testing.T) {
	ace := "owner@:rwxp--aARWcCos:-------:allow," +
		"user:alice:rwxp--aARWcCos:fd-----:allow:7777," + // here, as 2001
		"user:bob:r-------------:-------:allow:2003," + // not here
		"user:2004:r-------------:-------:allow:2004," + // only a number
		"group:staff:r-------------:-------:allow:9," + // here, as 3000
		"group:ghosts:r-------------:-------:deny:3333," + // not here
		"group@:r-----a-R-c--s:-------:allow," +
		"everyone@:r-----a-R-c--s:-------:allow"
	long := strings.Repeat("user:bob:r-------------:-------:allow:2003,", 40) + "user:alice:r-------------:-------:allow"
	in := tarOf(t,
		&tar.Header{Name: "photos/a", Typeflag: tar.TypeReg, PAXRecords: map[string]string{"SCHILY.acl.ace": ace}},
		&tar.Header{Name: "photos/p", Typeflag: tar.TypeReg, PAXRecords: map[string]string{
			"SCHILY.acl.access":  "user::rw-,user:alice:rw-:1,user:bob:r--:2003,group::r--,mask::rw-,other::r--",
			"SCHILY.acl.default": "user:bob:r--:2003"}},
		&tar.Header{Name: "photos/long", Typeflag: tar.TypeReg, PAXRecords: map[string]string{"SCHILY.acl.ace": long}},
		&tar.Header{Name: "photos/z", Typeflag: tar.TypeReg},
	)
	d := &aclDrops{}
	ru := tarRules{allowed: []string{"photos"}, users: map[string]int{"alice": 2001}, groups: map[string]int{"keelnas": 2000, "staff": 3000},
		owner: "carol", ownerUID: 2002, drops: d}
	var out bytes.Buffer
	if err := mvTarFilter(bytes.NewReader(in), &out, ru); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&out) // the pax framing (record lengths) read back
	got := map[string]map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(tr); string(b) != "xyz" {
			t.Errorf("%s: data %q", h.Name, b)
		}
		got[h.Name] = h.PAXRecords
	}
	if a := got["photos/a"]["SCHILY.acl.ace"]; a != "owner@:rwxp--aARWcCos:-------:allow,user:alice:rwxp--aARWcCos:fd-----:allow:2001,"+
		"group:staff:r-------------:-------:allow:3000,group@:r-----a-R-c--s:-------:allow,everyone@:r-----a-R-c--s:-------:allow" {
		t.Errorf("ace %q", a)
	}
	p := got["photos/p"]
	if p["SCHILY.acl.access"] != "user::rw-,user:alice:rw-:2001,group::r--,mask::rw-,other::r--" {
		t.Errorf("access %q", p["SCHILY.acl.access"])
	}
	if _, ok := p["SCHILY.acl.default"]; ok {
		t.Errorf("default kept: %q", p["SCHILY.acl.default"])
	}
	if l := got["photos/long"]["SCHILY.acl.ace"]; l != "user:alice:r-------------:-------:allow:2001" {
		t.Errorf("long %q", l)
	}
	if len(got) != 4 || d.n != 3+1+1+40 || fmt.Sprint(d.names) != "[bob 2004 @ghosts]" {
		t.Errorf("got %d entries, dropped %d %v", len(got), d.n, d.names)
	}
	// the task's note: one, added up over the streams
	task := &MoveTask{Pick: &MovePick{}, Notes: []moveMsg{{Text: "other"}}}
	task.Pick.noteACL(task, aclDrops{n: 2, names: []string{"bob", "2003"}})
	task.Pick.noteACL(task, aclDrops{n: 1, names: []string{"bob", "@ghosts"}})
	if len(task.Notes) != 2 || task.Notes[1].Text != "3 permission entries for people who do not exist here were left out: bob, 2003, @ghosts" || fmt.Sprint(task.Notes[1].Args) != "[3 bob, 2003, @ghosts]" {
		t.Errorf("notes %q", task.Notes)
	}
}

func TestMoveZfsDiff(t *testing.T) {
	out := "M\t/\t/shares/x/\n" +
		"+\tF\t/shares/x/a\\0040b\\0011c\n" +
		"R\tF\t/shares/x/in/f\t/other/place\n" +
		"M\tF\t/shares/x/.zfs/snapshot/s/f\n" +
		"bad line\n" +
		"-\t@\t/shares/x/in/l\n"
	d := parseZfsDiff(out, "/shares/x")
	got := fmt.Sprintf("%+v", d)
	if got != "[{change:43 typ:file path:a b\tc to:} {change:45 typ:file path:in/f to:} {change:45 typ:link path:in/l to:}]" {
		t.Errorf("parsed %s", got)
	}
	if !inSel("in/f", []string{"in"}) || inSel("inside/f", []string{"in"}) || !inSel("in", []string{"in"}) {
		t.Error("inSel")
	}
}

// A new share (the source's name by default), the fallback owner from the source share's
// names that exist here; a path that is not in the snapshot; cancel keeps the files.
func TestMovePickNewShare(t *testing.T) {
	_, sz, sts := moveSource(t)
	_, line := newToken(t, sts, `{"host":"127.0.0.1"}`)
	ds, dz, dts, _ := moveTarget(t)
	pf := &pickFake{owners: map[string]string{}, rec: map[string]string{}}
	fakeTar(t, pf)
	smp := t.TempDir()
	writeFile(t, smp, "a/f", 10, 1)
	sz.w.mu.Lock()
	sz.w.mps["tank/shares/docs"] = smp
	orig := sz.w.extra
	sz.w.extra = func(line string, a []string) (string, error, bool) {
		out, err, ok := orig(line, a)
		if err == nil && strings.HasPrefix(line, "zfs snapshot -o keelnas:move=") {
			_, n, _ := strings.Cut(a[4], "@")
			linkCopy(t, smp, filepath.Join(smp, ".zfs/snapshot", n))
		}
		return out, err, ok
	}
	sz.w.mu.Unlock()
	if c, m := do(t, dts, "POST", "/v1/users", `{"name":"bob","password":"pw"}`); c != 200 {
		t.Fatal(c, m)
	}
	dmp := t.TempDir()
	dz.w.mu.Lock()
	dorig := dz.w.extra
	dz.w.extra = func(line string, a []string) (string, error, bool) {
		if line == "zfs get -H -o value mountpoint tank/shares/docs" {
			return dmp + "\n", nil, true
		}
		return dorig(line, a)
	}
	dz.w.mu.Unlock()
	if c, m := do(t, dts, "POST", "/v1/moves/pick", `{"token":"`+line+`","dataset":"tank/luns/vol0"}`); c != 400 {
		t.Errorf("a volume: %d %v", c, m)
	}
	c, m := do(t, dts, "POST", "/v1/moves/pick", `{"token":"`+line+`","dataset":"tank/shares/docs"}`)
	if c != 200 {
		t.Fatal(c, m)
	}
	id := m["move"].(map[string]any)["id"].(string)
	var p pickPlan
	for i := 0; i < 300; i++ {
		if p = pickPlanOf(t, dts, id, `{"paths":["a","nope"]}`); !p.Counting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// docs on the source is rw alice, ro bob: alice is not here, so no owner by default
	if p.OK || p.Share != "docs" || !p.NewShare || p.Pool != "tank" || !hasProblem(p, "item") || !hasProblem(p, "owner") {
		t.Fatalf("plan %+v", p)
	}
	c, m = do(t, dts, "POST", "/v1/moves/"+id+"/start", `{"paths":["a"],"owner":"bob"}`)
	if c != 200 || m["state"] != "received" {
		t.Fatalf("start %d %v", c, m)
	}
	sh := ds.State().Share("docs")
	if sh == nil || fmt.Sprint(sh.RW, sh.RO) != "[] [bob]" || ds.mvGet(id).Pick.Target != "tank/shares/docs" {
		t.Errorf("share %+v", sh)
	}
	if b, err := os.ReadFile(filepath.Join(dmp, "a/f")); err != nil || len(b) != 10 {
		t.Errorf("a/f: %v", err)
	}
	// cancel: the source's snapshot goes, the files stay
	if c, m := do(t, dts, "POST", "/v1/moves/"+id+"/cancel", ``); c != 200 || m["state"] != "cancelled" {
		t.Errorf("cancel %d %v", c, m)
	}
	if _, err := os.Stat(filepath.Join(dmp, "a/f")); err != nil {
		t.Error("cancel removed files")
	}
	sz.w.mu.Lock()
	for _, x := range sz.snaps["tank/shares/docs"] {
		if strings.HasPrefix(x.name, MovePrefix) {
			t.Errorf("source kept %s", x.name)
		}
	}
	sz.w.mu.Unlock()
}
