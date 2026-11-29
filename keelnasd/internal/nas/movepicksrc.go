package nas

// Moving data between two keelNAS (docs/09), mode 2 ("挑选文件"), the source side: the calls
// tree, list, tar and changes of the port (srcRoutes), all reading from a keelmove- snapshot
// this token made (<mountpoint>/.zfs/snapshot/<snap>), and the sizes job (§5.2) that counts
// each such snapshot's directories once, kept on the system disk until the snapshot goes.
// Paths are relative to the dataset's root; "..", .zfs, .keelnas and symbolic links on the
// way are refused (a link as the last element is an entry like any other, never followed).

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"keelnas/internal/sys"
)

const (
	moveSizesFile = "move-sizes.json" // next to state.json: the counted snapshots
	sizesDepth    = 3                 // directories this deep are counted by the sizes job; deeper on demand
)

// ---- paths below a snapshot ----

// srcSnapDir is the root of a keelmove- snapshot of ds this token made, and ds's mountpoint.
func (s *Server) srcSnapDir(tok MoveToken, ds, snap string) (dir, mp string, err error) {
	d, err := s.srcDataset(ds)
	if err != nil {
		return "", "", err
	}
	if d.Type != "filesystem" {
		return "", "", bad("%s is not a file system", ds)
	}
	if !strings.HasPrefix(snap, MovePrefix) || !snapNameRE.MatchString(snap) {
		return "", "", forbidden("only keelmove- snapshots are read")
	}
	owner, err := s.Sys.Run("", "zfs", "get", "-H", "-o", "value", MoveOwnerProp, ds+"@"+snap)
	if err != nil {
		return "", "", notFound("no snapshot %s@%s", ds, snap)
	}
	if strings.TrimSpace(owner) != tok.ID {
		return "", "", forbidden("%s@%s was not made with this token", ds, snap)
	}
	out, err := s.Sys.Run("", "zfs", "get", "-H", "-o", "value", "mountpoint", ds)
	mp = strings.TrimSpace(out)
	if err != nil || !strings.HasPrefix(mp, "/") {
		return "", "", conflict("%s is not mounted", ds)
	}
	dir = filepath.Join(mp, ".zfs", "snapshot", snap)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", "", conflict("cannot read %s: %v", dir, err)
	}
	return dir, mp, nil
}

// pickRel checks rel below root: no "..", not .zfs or .keelnas, every element on the way a
// real directory (no symbolic link); the last one may be a link when lastLink. It returns the
// clean path ("." = the root) and the last element's Lstat.
func pickRel(root *os.Root, rel string, lastLink bool) (string, fs.FileInfo, error) {
	if strings.HasPrefix(rel, "/") {
		return "", nil, sys.ErrEscape
	}
	clean, err := sys.CleanRel(rel)
	if err != nil {
		return "", nil, err
	}
	if first, _, _ := strings.Cut(clean, "/"); first == ".zfs" || first == copyDir {
		return "", nil, sys.ErrEscape
	}
	fi, err := root.Lstat(".")
	if err != nil || clean == "." {
		return clean, fi, err
	}
	parts := strings.Split(clean, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		fi, err = root.Lstat(p)
		if err != nil {
			return "", nil, rootErrOf(err)
		}
		last := i == len(parts)-1
		if fi.Mode()&os.ModeSymlink != 0 && !(last && lastLink) {
			return "", nil, sys.ErrEscape
		}
		if !last && !fi.IsDir() {
			return "", nil, sys.ErrNotDir
		}
	}
	return clean, fi, nil
}

func rootErrOf(err error) error {
	if err != nil && strings.Contains(err.Error(), "escapes") {
		return sys.ErrEscape
	}
	return err
}

// pathErr turns a path check's error into the answer.
func pathErr(rel string, err error) error {
	switch {
	case errors.Is(err, sys.ErrEscape):
		return bad("bad path %q: %v", rel, err)
	case errors.Is(err, sys.ErrNotDir):
		return bad("%s: not a directory", rel)
	case errors.Is(err, fs.ErrNotExist):
		return notFound("no %s in the snapshot", rel)
	}
	return err
}

func depthOf(rel string) int {
	if rel == "." || rel == "" {
		return 0
	}
	return strings.Count(rel, "/") + 1
}

func entryType(m fs.FileMode) string {
	switch {
	case m.IsDir():
		return "dir"
	case m&os.ModeSymlink != 0:
		return "link"
	case m.IsRegular():
		return "file"
	}
	return "other"
}

// ---- the sizes job (docs/09 §5.2) ----

// mvSizes: the counted directories of one snapshot, "." and every directory down to
// sizesDepth: [bytes, files] of all below it.
type mvSizes map[string][2]int64

type sizesRun struct {
	n      atomic.Int64
	cancel context.CancelFunc
	start  time.Time
}

type mvSizesRT struct {
	mu      sync.Mutex
	loaded  bool
	done    map[string]mvSizes // "ds@snap" -> counted
	running map[string]*sizesRun
	failed  map[string]string
}

// mvCtime reads a status change time (tests replace it: their snapshots are hard links).
var mvCtime = sys.Ctime

// mvSizesGate: tests hold the counting here.
var mvSizesGate chan struct{}

func (s *Server) sizesPath() string { return filepath.Join(filepath.Dir(s.StatePath), moveSizesFile) }

func (s *Server) sizesLoadLocked() {
	if s.mvsz.loaded {
		return
	}
	s.mvsz.loaded, s.mvsz.done, s.mvsz.running, s.mvsz.failed = true, map[string]mvSizes{}, map[string]*sizesRun{}, map[string]string{}
	if b, err := s.Sys.ReadFile(s.sizesPath()); err == nil {
		json.Unmarshal(b, &s.mvsz.done)
	}
}

func (s *Server) sizesSaveLocked() {
	b, _ := json.Marshal(s.mvsz.done)
	if err := s.Sys.WriteFile(s.sizesPath(), b, 0o600); err != nil {
		s.Log.Printf("move: %s: %v", s.sizesPath(), err)
	}
}

// countTree sums [bytes, files] of everything below dir, which is rel below the dataset's root;
// with m, also each directory down to depth (from the dataset's root) into m. Files are all
// entries that are not directories.
func countTree(ctx context.Context, dir, rel string, depth int, m mvSizes, n *atomic.Int64) ([2]int64, error) {
	var total [2]int64
	base := depthOf(rel)
	add := func(k string, b int64) {
		v := m[k]
		v[0] += b
		v[1]++
		m[k] = v
	}
	_, err := sys.WalkTree(dir, []string{".zfs", copyDir}, func(r *os.Root, e sys.TreeEntry) error {
		if ctx.Err() != nil {
			return sys.ErrStop
		}
		if n != nil {
			n.Add(1)
		}
		full := pathpkg.Join(rel, e.Rel)
		if e.Info.IsDir() {
			if m != nil && depthOf(full) <= depth {
				m[full] = m[full]
			}
			return nil
		}
		b := e.Info.Size()
		total[0] += b
		total[1]++
		if m != nil {
			add(rel, b)
			for k := pathpkg.Dir(full); k != "." && depthOf(k) > base; k = pathpkg.Dir(k) {
				if depthOf(k) <= depth {
					add(k, b)
				}
			}
		}
		return nil
	})
	if ctx.Err() != nil {
		return total, ctx.Err()
	}
	return total, err
}

// sizesFor is the snapshot's counted directories, nil while counting (started here when it is
// not running yet), and the error of a count that failed (asking again counts again).
func (s *Server) sizesFor(key, dir string) (mvSizes, string) {
	s.mvsz.mu.Lock()
	defer s.mvsz.mu.Unlock()
	s.sizesLoadLocked()
	if m, ok := s.mvsz.done[key]; ok {
		return m, ""
	}
	if s.mvsz.running[key] != nil {
		return nil, ""
	}
	if e := s.mvsz.failed[key]; e != "" {
		delete(s.mvsz.failed, key)
		return nil, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &sizesRun{cancel: cancel, start: s.now()}
	s.mvsz.running[key] = run
	gate := mvSizesGate
	go func() {
		defer cancel()
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
			}
		}
		m := mvSizes{}
		_, err := countTree(ctx, dir, ".", sizesDepth, m, &run.n)
		s.mvsz.mu.Lock()
		defer s.mvsz.mu.Unlock()
		if s.mvsz.running[key] != run { // dropped meanwhile
			return
		}
		delete(s.mvsz.running, key)
		if err != nil {
			s.mvsz.failed[key] = err.Error()
			s.Log.Printf("move: counting %s: %v", key, err)
			return
		}
		s.mvsz.done[key] = m
		s.sizesSaveLocked()
		s.Log.Printf("move: counted %s: %d entries, %d bytes", key, run.n.Load(), m["."][0])
	}()
	return nil, ""
}

// sizesDrop forgets a snapshot's sizes (it is gone).
func (s *Server) sizesDrop(key string) {
	s.mvsz.mu.Lock()
	defer s.mvsz.mu.Unlock()
	s.sizesLoadLocked()
	if r := s.mvsz.running[key]; r != nil {
		r.cancel()
		delete(s.mvsz.running, key)
	}
	delete(s.mvsz.failed, key)
	if _, ok := s.mvsz.done[key]; ok {
		delete(s.mvsz.done, key)
		s.sizesSaveLocked()
	}
}

// sizesSweep (Tick) drops the sizes of snapshots that are gone.
func (s *Server) sizesSweep() {
	if _, err := s.Sys.ReadFile(s.sizesPath()); err != nil {
		return
	}
	s.mvsz.mu.Lock()
	s.sizesLoadLocked()
	var keys []string
	for k := range s.mvsz.done {
		keys = append(keys, k)
	}
	s.mvsz.mu.Unlock()
	for _, k := range keys {
		if _, err := s.Sys.Run("", "zfs", "list", "-H", "-o", "name", "-t", "snapshot", k); err != nil {
			s.Log.Printf("move: %s is gone, so are its sizes", k)
			s.sizesDrop(k)
		}
	}
}

// sizesJobs: the counting jobs (GET /v1/jobs, kind "sizes").
func (s *Server) sizesJobs() []Job {
	s.mvsz.mu.Lock()
	defer s.mvsz.mu.Unlock()
	var out []Job
	for k, r := range s.mvsz.running {
		ds, _, _ := strings.Cut(k, "@")
		out = append(out, Job{ID: "sizes-" + k, Kind: "sizes", Dataset: ds, State: "counting", Files: r.n.Load(), Errors: []string{}, Started: r.start.Format(time.RFC3339)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ---- tree ----

type mvTreeEntry struct {
	sys.DirEntry
	TreeSize  *int64 `json:"tree_size,omitempty"`
	TreeFiles *int64 `json:"tree_files,omitempty"`
	Counting  bool   `json:"counting,omitempty"` // a directory whose size is not known yet
}

// GET /backup/v1/tree?ds=D&snap=S&path=P: one directory of the snapshot; directories with the
// size and number of files of all below them, or counting.
func (s *Server) srcTree(r *http.Request, tok MoveToken) (any, error) {
	q := r.URL.Query()
	ds, snap, rel := q.Get("ds"), q.Get("snap"), q.Get("path")
	dir, _, err := s.srcSnapDir(tok, ds, snap)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	clean, fi, err := pickRel(root, rel, false)
	if err != nil {
		return nil, pathErr(rel, err)
	}
	if !fi.IsDir() {
		return nil, pathErr(rel, sys.ErrNotDir)
	}
	ents, trunc, err := sys.ListDir(dir, clean, maxEntries)
	if err != nil {
		return nil, pathErr(rel, err)
	}
	sizes, serr := s.sizesFor(ds+"@"+snap, dir)
	out := []mvTreeEntry{}
	counting := false
	for _, e := range ents {
		if clean == "." && (e.Name == ".zfs" || e.Name == copyDir) {
			continue
		}
		te := mvTreeEntry{DirEntry: e}
		if e.Dir && !e.Link {
			child := pathpkg.Join(clean, e.Name)
			switch {
			case depthOf(child) > sizesDepth: // counted now
				if v, err := countTree(r.Context(), filepath.Join(dir, child), child, 0, nil, nil); err == nil {
					te.TreeSize, te.TreeFiles = &v[0], &v[1]
				}
			case sizes != nil:
				v := sizes[child]
				te.TreeSize, te.TreeFiles = &v[0], &v[1]
			default:
				te.Counting, counting = true, true
			}
		}
		out = append(out, te)
	}
	res := map[string]any{"dataset": ds, "snap": snap, "path": strings.TrimPrefix(clean, "."), "entries": out, "truncated": trunc, "counting": counting}
	if sizes != nil && depthOf(clean) <= sizesDepth {
		v := sizes[clean]
		res["tree_size"], res["tree_files"] = v[0], v[1]
	}
	if serr != "" {
		res["sizes_error"] = serr
	}
	return res, nil
}

// ---- list ----

// mvListEntry is one line of GET list; the last line is {"end": true, "entries": N}.
type mvListEntry struct {
	Path    string   `json:"path,omitempty"`
	Type    string   `json:"type,omitempty"` // dir, file, link, other
	Size    int64    `json:"size,omitempty"`
	Mtime   int64    `json:"mtime,omitempty"` // ns
	Ctime   int64    `json:"ctime,omitempty"` // ns
	End     bool     `json:"end,omitempty"`
	Entries int64    `json:"entries,omitempty"`
	Errors  []string `json:"errors,omitempty"` // entries that could not be read (at most 20)
}

func listEntry(rel string, fi fs.FileInfo) mvListEntry {
	e := mvListEntry{Path: rel, Type: entryType(fi.Mode()), Mtime: fi.ModTime().UnixNano(), Ctime: mvCtime(fi)}
	if !fi.IsDir() {
		e.Size = fi.Size()
	}
	return e
}

// walkSnap visits clean (checked by pickRel) and, when it is a directory, all below it (a
// directory before what it holds).
func walkSnap(ctx context.Context, dir, clean string, fi fs.FileInfo, visit func(rel string, fi fs.FileInfo) error) ([]error, error) {
	if !fi.IsDir() {
		return nil, visit(clean, fi)
	}
	var skip []string
	if clean == "." {
		skip = []string{".zfs", copyDir}
	}
	return sys.WalkTree(filepath.Join(dir, clean), skip, func(r *os.Root, e sys.TreeEntry) error {
		if ctx.Err() != nil {
			return sys.ErrStop
		}
		return visit(pathpkg.Join(clean, e.Rel), e.Info)
	})
}

// GET /backup/v1/list?ds=D&snap=S&path=P: P and everything below it, one JSON line each
// (P first, then each directory before what it holds), then the end line. A walk that breaks
// breaks the connection: without the end line the list is not taken as whole.
func (s *Server) srcList(w http.ResponseWriter, r *http.Request, tok MoveToken) error {
	q := r.URL.Query()
	rel := q.Get("path")
	dir, _, err := s.srcSnapDir(tok, q.Get("ds"), q.Get("snap"))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	clean, fi, err := pickRel(root, rel, true)
	root.Close()
	if err != nil {
		return pathErr(rel, err)
	}
	w.Header().Set("Content-Type", "application/jsonl")
	w.WriteHeader(http.StatusOK)
	bw := bufio.NewWriterSize(w, 256<<10)
	enc := json.NewEncoder(bw)
	var n int64
	errs, err := walkSnap(r.Context(), dir, clean, fi, func(p string, fi fs.FileInfo) error {
		n++
		return enc.Encode(listEntry(p, fi))
	})
	if err != nil {
		s.Log.Printf("move: token %s: list %s broke: %v", tok.ID, clean, err)
		panic(http.ErrAbortHandler)
	}
	end := mvListEntry{End: true, Entries: n}
	for _, e := range errs {
		end.Errors = append(end.Errors, e.Error())
	}
	enc.Encode(end)
	return bw.Flush()
}

// ---- tar ----

// tarCmd: FreeBSD's tar is bsdtar; elsewhere (tests on Linux) bsdtar by its name.
func tarCmd() string {
	if runtime.GOOS == "freebsd" {
		return "tar"
	}
	if _, err := exec.LookPath("bsdtar"); err == nil {
		return "bsdtar"
	}
	return "tar"
}

// mvTarC starts `tar -c` in dir for these paths (relative, checked; read NUL-separated from
// stdin, each as ./P so that no name is taken as an option or as -C): a pax stream with NFSv4
// ACLs, extended attributes and file flags; recurse=false takes only the entries themselves.
// Close waits for tar and returns its error (tests replace it).
var mvTarC = func(ctx context.Context, dir string, recurse bool, paths []string) (io.ReadCloser, error) {
	args := []string{"-c", "-f", "-", "--format", "pax", "--acls", "--xattrs", "--fflags", "--one-file-system"}
	if !recurse {
		args = append(args, "-n")
	}
	args = append(args, "-C", dir, "--null", "-T", "-")
	cmd := exec.CommandContext(ctx, tarCmd(), args...)
	var in strings.Builder
	for _, p := range paths {
		in.WriteString("./" + p + "\x00")
	}
	cmd.Stdin = strings.NewReader(in.String())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &tarReader{out, cmd, &stderr}, nil
}

type tarReader struct {
	io.ReadCloser
	cmd    *exec.Cmd
	stderr *strings.Builder
}

func (c *tarReader) Close() error {
	c.ReadCloser.Close()
	if err := c.cmd.Wait(); err != nil {
		return fmt.Errorf("tar -c: %v: %s", err, strings.TrimSpace(c.stderr.String()))
	}
	return nil
}

// mvTarBody is POST tar's body: paths are taken alone (a directory without what it holds),
// trees with all they hold.
type mvTarBody struct {
	Paths []string `json:"paths"`
	Trees []string `json:"trees"`
}

// decodeBig: decode for bodies larger than decode's 1 MiB (path lists).
func decodeBig(r *http.Request, v any) error {
	d := json.NewDecoder(io.LimitReader(r.Body, 256<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return bad("bad request: %v", err)
	}
	return nil
}

// GET /backup/v1/tar?ds=D&snap=S&path=P: P and all below it.
// POST /backup/v1/tar?ds=D&snap=S {"paths", "trees"}: only these (what is not in the snapshot
// is left out; X-Keelnas-Skipped says how many). A tar that fails after the first bytes breaks
// the connection.
func (s *Server) srcTar(w http.ResponseWriter, r *http.Request, tok MoveToken) error {
	q := r.URL.Query()
	dir, _, err := s.srcSnapDir(tok, q.Get("ds"), q.Get("snap"))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var paths []string
	recurse := r.Method == http.MethodGet
	skipped := 0
	if recurse {
		rel := q.Get("path")
		clean, _, err := pickRel(root, rel, true)
		if err != nil {
			return pathErr(rel, err)
		}
		paths = []string{clean}
	} else {
		var body mvTarBody
		if err := decodeBig(r, &body); err != nil {
			return err
		}
		seen := map[string]bool{}
		take := func(rel string, tree bool) error {
			clean, fi, err := pickRel(root, rel, true)
			if errors.Is(err, fs.ErrNotExist) {
				skipped++
				return nil
			}
			if err != nil {
				return pathErr(rel, err)
			}
			if !tree {
				if !seen[clean] {
					seen[clean] = true
					paths = append(paths, clean)
				}
				return nil
			}
			_, err = walkSnap(r.Context(), dir, clean, fi, func(p string, _ fs.FileInfo) error {
				if !seen[p] {
					seen[p] = true
					paths = append(paths, p)
				}
				return nil
			})
			return err
		}
		for _, p := range body.Trees {
			if err := take(p, true); err != nil {
				return err
			}
		}
		for _, p := range body.Paths {
			if err := take(p, false); err != nil {
				return err
			}
		}
		sort.Strings(paths) // a directory before what it holds
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("X-Keelnas-Skipped", strconv.Itoa(skipped))
	if len(paths) == 0 {
		w.WriteHeader(http.StatusOK)
		w.Write(make([]byte, 1024)) // an empty archive
		return nil
	}
	rc, err := mvTarC(r.Context(), dir, recurse, paths)
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusOK)
	n, cerr := io.Copy(w, rc)
	if err := rc.Close(); err != nil || cerr != nil {
		s.Log.Printf("move: token %s: tar of %d paths broke after %d bytes: %v %v", tok.ID, len(paths), n, err, cerr)
		panic(http.ErrAbortHandler)
	}
	s.Log.Printf("move: token %s: tar of %d paths (recurse %v) from %s@%s, %d bytes", tok.ID, len(paths), recurse, q.Get("ds"), q.Get("snap"), n)
	return nil
}

// ---- changes (docs/09 §6.2) ----

// mvChange is one entry of a class. Now: where an entry moved out of the selection is now.
// Tree: a directory moved in, fetched with all it holds (zfs diff names only the directory).
type mvChange struct {
	Path string `json:"path"`
	Type string `json:"type"` // file, dir, link, other
	Size int64  `json:"size"`
	Now  string `json:"now,omitempty"`
	Tree bool   `json:"tree,omitempty"`
}

type mvChangeClass struct {
	Count   int        `json:"count"`
	Bytes   int64      `json:"bytes"`
	Entries []mvChange `json:"entries"`
	More    bool       `json:"more,omitempty"` // entries is cut (the target keeps the first ones)
}

func (c *mvChangeClass) add(e mvChange) {
	c.Count++
	c.Bytes += e.Size
	c.Entries = append(c.Entries, e)
}

// mvChanges: the four classes. Dropped: reported modified by zfs diff with the same ctime on
// both sides (only read, atime=on).
type mvChanges struct {
	From     string        `json:"from"`
	To       string        `json:"to"` // "" = now
	Time     string        `json:"time"`
	Added    mvChangeClass `json:"added"`
	Modified mvChangeClass `json:"modified"`
	Deleted  mvChangeClass `json:"deleted"`
	MovedOut mvChangeClass `json:"moved_out"`
	Dropped  int           `json:"dropped"`
}

func (c *mvChanges) none() bool {
	return c.Added.Count+c.Modified.Count+c.Deleted.Count+c.MovedOut.Count == 0
}

// zdiff is one line of `zfs diff -H -F`.
type zdiff struct {
	change byte // + - M R
	typ    string
	path   string // relative to the dataset's root
	to     string // R: the new name
}

// unescapeDiff undoes zfs diff's \0ooo (four octal digits) for bytes that are not printable.
func unescapeDiff(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+5 <= len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+5], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 4
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func diffType(c string) string {
	switch c {
	case "F":
		return "file"
	case "/":
		return "dir"
	case "@":
		return "link"
	}
	return "other"
}

// parseZfsDiff reads `zfs diff -H -F` (change, type, path[, new path]) with paths below mp.
func parseZfsDiff(out, mp string) []zdiff {
	rel := func(p string) (string, bool) {
		p = unescapeDiff(p)
		r, ok := strings.CutPrefix(p, strings.TrimSuffix(mp, "/")+"/")
		if !ok || r == "" {
			return "", false
		}
		if first, _, _ := strings.Cut(r, "/"); first == ".zfs" || first == copyDir {
			return "", false
		}
		return r, true
	}
	var res []zdiff
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 3 || len(f[0]) != 1 {
			continue
		}
		d := zdiff{change: f[0][0], typ: diffType(f[1])}
		var ok bool
		if d.path, ok = rel(f[2]); !ok {
			continue
		}
		if d.change == 'R' {
			if len(f) < 4 {
				continue
			}
			if d.to, ok = rel(f[3]); !ok {
				d.change, d.to = '-', "" // renamed to where this dataset does not show it: gone
			}
		}
		res = append(res, d)
	}
	return res
}

// inSel: p is one of the selected paths or below one.
func inSel(p string, sel []string) bool {
	for _, s := range sel {
		if p == s || strings.HasPrefix(p, s+"/") {
			return true
		}
	}
	return false
}

// classify sorts zfs diff's lines into the four classes of §6.2. from and to are the roots of
// the snapshot and of now (or of the later snapshot): sizes come from the side that has the
// entry, and a "modified" one whose ctime is the same on both sides is dropped (it was only
// read: atime=on). A rename is a delete of the old name and an add of the new one; across
// the selection's border it is "moved in" (added) or "moved out".
func classify(diffs []zdiff, sel []string, from, to string) *mvChanges {
	c := &mvChanges{}
	stat := func(root, p string) (fs.FileInfo, bool) {
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
		return fi, err == nil
	}
	sizeAt := func(root, p string) int64 {
		if fi, ok := stat(root, p); ok && !fi.IsDir() {
			return fi.Size()
		}
		return 0
	}
	treeSize := func(root, p string) int64 {
		v, err := countTree(context.Background(), filepath.Join(root, p), p, 0, nil, nil)
		if err != nil {
			return 0
		}
		return v[0]
	}
	added := func(p, typ string, tree bool) {
		e := mvChange{Path: p, Type: typ, Size: sizeAt(to, p)}
		if tree && typ == "dir" {
			e.Tree, e.Size = true, treeSize(to, p)
		}
		c.Added.add(e)
	}
	for _, d := range diffs {
		switch d.change {
		case '+':
			if inSel(d.path, sel) {
				added(d.path, d.typ, false)
			}
		case '-':
			if inSel(d.path, sel) {
				c.Deleted.add(mvChange{Path: d.path, Type: d.typ, Size: sizeAt(from, d.path)})
			}
		case 'M':
			if !inSel(d.path, sel) {
				continue
			}
			a, okA := stat(from, d.path)
			b, okB := stat(to, d.path)
			if okA && okB && mvCtime(a) == mvCtime(b) {
				c.Dropped++
				continue
			}
			c.Modified.add(mvChange{Path: d.path, Type: d.typ, Size: sizeAt(to, d.path)})
		case 'R':
			inOld, inNew := inSel(d.path, sel), inSel(d.to, sel)
			switch {
			case inOld && inNew:
				c.Deleted.add(mvChange{Path: d.path, Type: d.typ, Size: sizeAt(from, d.path)})
				added(d.to, d.typ, true)
			case inOld:
				e := mvChange{Path: d.path, Type: d.typ, Size: sizeAt(from, d.path), Now: d.to}
				if d.typ == "dir" {
					e.Size = treeSize(from, d.path)
				}
				c.MovedOut.add(e)
			case inNew:
				added(d.to, d.typ, true)
			}
		}
	}
	for _, cl := range []*mvChangeClass{&c.Added, &c.Modified, &c.Deleted, &c.MovedOut} {
		if cl.Entries == nil {
			cl.Entries = []mvChange{}
		}
		sort.Slice(cl.Entries, func(i, j int) bool { return cl.Entries[i].Path < cl.Entries[j].Path })
	}
	return c
}

// GET /backup/v1/changes?ds=D&snap=S[&to=T]&sel=P&sel=Q…, or POST with {"sel": […]} (a long
// selection does not fit into a URL): what changed from S to now (or to T, a later keelmove-
// snapshot of this token) inside the selection, in the four classes.
func (s *Server) srcChanges(r *http.Request, tok MoveToken) (any, error) {
	q := r.URL.Query()
	ds, snap, toSnap := q.Get("ds"), q.Get("snap"), q.Get("to")
	from, mp, err := s.srcSnapDir(tok, ds, snap)
	if err != nil {
		return nil, err
	}
	to := mp
	args := []string{"diff", "-H", "-F", ds + "@" + snap}
	if toSnap != "" {
		if to, _, err = s.srcSnapDir(tok, ds, toSnap); err != nil {
			return nil, err
		}
		args = append(args, ds+"@"+toSnap)
	}
	sel := q["sel"]
	if r.Method == http.MethodPost {
		var body struct {
			Sel []string `json:"sel"`
		}
		if err := decodeBig(r, &body); err != nil {
			return nil, err
		}
		sel = body.Sel
	}
	if len(sel) == 0 {
		return nil, bad("sel: the selected paths")
	}
	sel = slices.Clone(sel)
	for i, p := range sel {
		c, err := sys.CleanRel(p)
		if err != nil || c == "." || strings.HasPrefix(p, "/") {
			return nil, bad("bad selected path %q", p)
		}
		sel[i] = c
	}
	out, err := s.Sys.Run("", "zfs", args...)
	if err != nil {
		return nil, err
	}
	c := classify(parseZfsDiff(out, mp), sel, from, to)
	c.From, c.To, c.Time = snap, toSnap, s.now().Format(time.RFC3339)
	return c, nil
}
