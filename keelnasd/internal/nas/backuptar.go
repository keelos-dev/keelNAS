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
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Sources without ZFS (docs/10-tar-source-request.md): info says stream "tar", send gives the
// whole of a snapshot as one tar whose last member is .keelbackup/manifest.json (every file's
// size and sha256, in the tar's order). keelNAS unpacks it over the copy's own dataset
// <pool>/keelbackup/<name>, rewriting only the blocks that differ, checks it against the
// manifest, drops what the manifest no longer names and snapshots the dataset under the source's
// snapshot name. A fetch that fails goes back to the snapshot before it: every snapshot is one
// whole, checked copy of the source.

const (
	bkManifest          = ".keelbackup/manifest.json"
	bkManifestMax       = 64 << 20
	DefaultBackupMaxGiB = 50      // a tar source's stream may be this large (BackupSource.MaxGiB)
	bkTarReserve        = 1 << 30 // room a fetch leaves free in the pool
	bkTarChunk          = 128 << 10
)

// bkTarRoot is where a tar source's dataset is mounted while a fetch unpacks into it (root only).
var bkTarRoot = "/var/run/keelnas-backup"

var bkSnapNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// bkTarMount mounts the copy's dataset (mountpoint=legacy) for writing; tests replace it.
var bkTarMount = func(s *Server, ds, name string) (string, func() error, error) {
	if err := os.MkdirAll(bkTarRoot, 0o700); err != nil {
		return "", nil, err
	}
	os.Chmod(bkTarRoot, 0o700)
	mp := filepath.Join(bkTarRoot, name)
	if err := os.MkdirAll(mp, 0o700); err != nil {
		return "", nil, err
	}
	if _, err := s.Sys.Run("", "mount", "-t", "zfs", "-o", "noexec,nosuid", ds, mp); err != nil {
		return "", nil, fmt.Errorf("mount %s: %v", ds, err)
	}
	return mp, func() error {
		if _, err := s.Sys.Run("", "umount", mp); err != nil {
			if _, err2 := s.Sys.Run("", "umount", "-f", mp); err2 != nil {
				return fmt.Errorf("umount %s: %v", mp, err)
			}
		}
		os.Remove(mp)
		return nil
	}, nil
}

// bkTarSnapDir gives a directory with the files of a copy's snapshot (mounted read-only) and
// what to call when done; tests replace it.
var bkTarSnapDir = func(s *Server, ds, snap string) (string, func(), error) { return s.mountSnap(ds, snap) }

func (src BackupSource) maxBytes() int64 {
	if src.MaxGiB > 0 {
		return int64(src.MaxGiB) << 30
	}
	return DefaultBackupMaxGiB << 30
}

// bkFetchTar fetches the newest snapshot of a tar source.
func (s *Server) bkFetchTar(ctx context.Context, src BackupSource, in *bkInfo, moved *atomic.Int64, keep BackupKeep) (string, int64, error) {
	to := in.Snapshots[len(in.Snapshots)-1].Name
	if !bkSnapNameRE.MatchString(to) {
		return "", 0, fmt.Errorf("the source's snapshot name %q is not one keelNAS takes (letters, digits, . _ -)", to)
	}
	ds := src.Pool + "/" + BackupDS + "/" + src.Name
	have := s.bkSnaps(ds)
	last := ""
	if len(have) > 0 {
		last = have[len(have)-1].Name
		if last == to {
			return to, 0, nil // nothing new
		}
		for _, x := range have {
			if x.Name == to {
				return "", 0, fmt.Errorf("the source's newest snapshot %s is older than the newest here (%s)", to, last)
			}
		}
	}
	_, lerr := s.Sys.Run("", "zfs", "list", "-H", "-o", "name", ds)
	exists := lerr == nil
	// start from the last good state: what a fetch that died half-way left goes first
	if exists && last == "" {
		if _, err := s.run("", "zfs", "destroy", "-r", ds); err != nil {
			return "", 0, fmt.Errorf("clear %s: %v", ds, err)
		}
		exists = false
	}
	if !exists {
		// mountpoint=legacy: mounted only by a fetch, at a place of root's; never by zfs mount -a
		if _, err := s.run("", "zfs", "create", "-o", "mountpoint=legacy", "-o", "canmount=noauto", "-o", "exec=off",
			"-o", "setuid=off", "-o", "readonly=on", ds); err != nil {
			return "", 0, fmt.Errorf("make %s: %v", ds, err)
		}
	} else if _, err := s.run("", "zfs", "rollback", ds+"@"+last); err != nil {
		return "", 0, fmt.Errorf("rollback %s@%s: %v", ds, last, err)
	}
	avail := int64(-1)
	if a, err := s.Sys.Run("", "zfs", "get", "-H", "-p", "-o", "value", "available", ds); err == nil {
		if v, err := strconv.ParseInt(strings.TrimSpace(a), 10, 64); err == nil {
			avail = v
		}
	}
	// whatever happens below, the dataset ends read-only and without half a copy
	undo := func() {
		if last != "" {
			if _, err := s.run("", "zfs", "rollback", ds+"@"+last); err != nil {
				s.Log.Printf("backup %s: rollback to %s: %v", src.Name, last, err)
			}
			s.run("", "zfs", "set", "readonly=on", ds)
		} else if _, err := s.run("", "zfs", "destroy", "-r", ds); err != nil {
			s.Log.Printf("backup %s: clear %s: %v", src.Name, ds, err)
		}
	}
	if _, err := s.run("", "zfs", "set", "readonly=off", ds); err != nil {
		undo()
		return "", 0, fmt.Errorf("open %s for writing: %v", ds, err)
	}
	mp, umount, err := bkTarMount(s, ds, src.Name)
	if err != nil {
		undo()
		return "", 0, err
	}
	resp, err := bkRequest(ctx, src, "GET", "/backup/v1/send?to="+to, nil)
	if err != nil {
		umount()
		undo()
		return "", 0, err
	}
	cr := &countingReader{r: resp.Body, m: moved}
	err = bkUnpack(ctx, mp, cr, to, src.maxBytes(), avail)
	resp.Body.Close()
	if uerr := umount(); err == nil {
		err = uerr
	}
	if err == nil {
		if _, err = s.run("", "zfs", "set", "readonly=on", ds); err == nil {
			if _, err = s.run("", "zfs", "snapshot", ds+"@"+to); err != nil {
				err = fmt.Errorf("snapshot %s@%s: %v", ds, to, err)
			}
		}
	}
	if err != nil {
		undo()
		return "", cr.n, err
	}
	s.bkFinish(ctx, src, ds, to, keep)
	return to, cr.n, nil
}

// tarPath checks a member's name: relative, no "..", "." or empty part.
func tarPath(name string, dir bool) (string, error) {
	if dir {
		name = strings.TrimSuffix(name, "/")
	}
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("the stream has a member with the path %q", name)
	}
	for _, el := range strings.Split(name, "/") {
		if el == "" || el == "." || el == ".." {
			return "", fmt.Errorf("the stream has a member with the path %q", name)
		}
	}
	return name, nil
}

type bkManifestFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// bkUnpack unpacks a source's tar over the directory mp and leaves there exactly what its
// manifest names (and the manifest). Only plain files and directories are taken; anything else,
// a path that leaves mp, a missing or wrong manifest fails the whole (the caller rolls back).
// Files are compared block by block with what is there: only blocks that differ are written.
func bkUnpack(ctx context.Context, mp string, stream io.Reader, snap string, max, avail int64) error {
	root, err := os.OpenRoot(mp)
	if err != nil {
		return err
	}
	defer root.Close()
	root.Chmod(".", 0o700) // the dataset's own directory too: a mounted snapshot shows nothing to others
	tr := tar.NewReader(stream)
	var got []bkManifestFile
	seen := map[string]bool{}
	dirs := map[string]bool{".": true}
	var manifest []byte
	var total, wrote int64
	mkdirs := func(d string) error {
		if dirs[d] {
			return nil
		}
		cur := ""
		for _, el := range strings.Split(d, "/") {
			cur = path.Join(cur, el)
			if dirs[cur] {
				continue
			}
			if seen[cur] {
				return fmt.Errorf("the stream has %q as a file and as a directory", cur)
			}
			if fi, err := root.Lstat(cur); err == nil && !fi.IsDir() {
				if err := root.RemoveAll(cur); err != nil {
					return err
				}
			}
			if err := root.Mkdir(cur, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			root.Chmod(cur, 0o700)
			dirs[cur] = true
		}
		return nil
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("the stream broke: %v", err)
		}
		if manifest != nil {
			return fmt.Errorf("the stream goes on after its manifest (%q)", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			name, err := tarPath(hdr.Name, true)
			if err != nil {
				return err
			}
			if err := mkdirs(name); err != nil {
				return err
			}
			continue
		case tar.TypeReg:
		default:
			return fmt.Errorf("the stream has %q, which is neither a file nor a directory (type %q): refused", hdr.Name, string(hdr.Typeflag))
		}
		name, err := tarPath(hdr.Name, false)
		if err != nil {
			return err
		}
		if seen[name] || dirs[name] {
			return fmt.Errorf("the stream has %q twice", name)
		}
		if strings.HasPrefix(name, path.Dir(bkManifest)+"/") && name != bkManifest {
			return fmt.Errorf("the stream has %q: that directory is the manifest's", name)
		}
		if hdr.Size < 0 || (name == bkManifest && hdr.Size > bkManifestMax) {
			return fmt.Errorf("the stream's %q has the size %d", name, hdr.Size)
		}
		if total += hdr.Size; total > max {
			return fmt.Errorf("the stream is larger than %d GiB, the limit of this source: nothing kept (raise the limit under Edit if this is right)", max>>30)
		}
		if err := mkdirs(path.Dir(name)); err != nil {
			return err
		}
		if fi, err := root.Lstat(name); err == nil && !fi.Mode().IsRegular() {
			if err := root.RemoveAll(name); err != nil {
				return err
			}
		}
		var keepCopy *bytes.Buffer
		var r io.Reader = tr
		if name == bkManifest {
			keepCopy = &bytes.Buffer{}
			r = io.TeeReader(tr, keepCopy)
		}
		sum, w, err := bkWriteFile(ctx, root, name, r, hdr.Size)
		wrote += w
		if err != nil {
			return err
		}
		if avail >= 0 && wrote > avail-bkTarReserve {
			return errors.New("not enough room on the storage for this copy: nothing kept")
		}
		if name == bkManifest {
			manifest = keepCopy.Bytes()
			continue
		}
		seen[name] = true
		got = append(got, bkManifestFile{name, hdr.Size, sum})
	}
	if manifest == nil {
		return errors.New("the stream ended without its manifest (cut off, or the source failed while sending): nothing kept")
	}
	var mf struct {
		Format   int              `json:"format"`
		Snapshot string           `json:"snapshot"`
		Files    []bkManifestFile `json:"files"`
	}
	if err := json.Unmarshal(manifest, &mf); err != nil {
		return fmt.Errorf("the manifest cannot be read: %v", err)
	}
	if mf.Format != 1 {
		return fmt.Errorf("the manifest has format %d: keelNAS knows 1", mf.Format)
	}
	if mf.Snapshot != snap {
		return fmt.Errorf("the manifest is of snapshot %q, asked was %q", mf.Snapshot, snap)
	}
	for i, f := range mf.Files {
		if i >= len(got) {
			return fmt.Errorf("the manifest names %q, which the stream did not bring", f.Path)
		}
		g := got[i]
		switch {
		case g.Path != f.Path:
			return fmt.Errorf("the stream brought %q where the manifest names %q", g.Path, f.Path)
		case g.Size != f.Size:
			return fmt.Errorf("%s: %d bytes came, the manifest says %d", f.Path, g.Size, f.Size)
		case g.SHA256 != strings.ToLower(f.SHA256):
			return fmt.Errorf("%s: the contents are not what the manifest says (sha256)", f.Path)
		}
	}
	if len(got) > len(mf.Files) {
		return fmt.Errorf("the stream brought %q, which the manifest does not name", got[len(mf.Files)].Path)
	}
	// what this copy of the source no longer has goes (it stays in the older snapshots)
	var drop []string
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if !dirs[p] {
				drop = append(drop, p)
				return fs.SkipDir
			}
			return nil
		}
		if !seen[p] && p != bkManifest {
			drop = append(drop, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range drop {
		if err := root.RemoveAll(p); err != nil {
			return err
		}
	}
	return nil
}

// bkWriteFile makes the file name hold the next size bytes of r, writing only the blocks that
// differ from what the file holds already; it returns their sha256 and how much it wrote.
func bkWriteFile(ctx context.Context, root *os.Root, name string, r io.Reader, size int64) (string, int64, error) {
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	f.Chmod(0o600)
	h := sha256.New()
	buf, old := make([]byte, bkTarChunk), make([]byte, bkTarChunk)
	var off, wrote int64
	for off < size {
		if err := ctx.Err(); err != nil {
			return "", wrote, err
		}
		n := int(min(int64(len(buf)), size-off))
		if _, err := io.ReadFull(r, buf[:n]); err != nil {
			return "", wrote, fmt.Errorf("the stream broke in %s: %v", name, err)
		}
		h.Write(buf[:n])
		if m, _ := f.ReadAt(old[:n], off); m != n || !bytes.Equal(old[:n], buf[:n]) {
			if _, err := f.WriteAt(buf[:n], off); err != nil {
				return "", wrote, fmt.Errorf("write %s: %v", name, err)
			}
			wrote += int64(n)
		}
		off += int64(n)
	}
	if fi, err := f.Stat(); err != nil {
		return "", wrote, err
	} else if fi.Size() != size {
		if err := f.Truncate(size); err != nil {
			return "", wrote, err
		}
	}
	if err := f.Close(); err != nil {
		return "", wrote, fmt.Errorf("write %s: %v", name, err)
	}
	return hex.EncodeToString(h.Sum(nil)), wrote, nil
}

// ---- taking a copy out ----

var bkDownMu sync.Mutex // one download at a time (a snapshot is mounted once)

// StreamHeader: a request for a download carries it when what forwards the request passes the
// body through as it comes (a keel that buffers replies does not send it and gets a 400 instead
// of half a gigabyte to hold).
const StreamHeader = "X-Keel-Stream"

// GET /v1/backups/{name}/download?snap=S: the files of that snapshot of a tar source as one tar,
// in the manifest's order with the manifest last: what the source sent. With probe=1: only
// whether the download can go through ({"ok":true}).
func (s *Server) getBackupDownload(w http.ResponseWriter, r *http.Request) {
	name, snap := r.PathValue("name"), r.URL.Query().Get("snap")
	src := s.State().backupSource(name)
	var err error
	switch {
	case src == nil:
		err = notFound("backup source %s", name)
	case src.Stream != "tar":
		err = bad("%s is fetched as a ZFS copy: only copies of sources without ZFS can be downloaded", name)
	case !bkSnapNameRE.MatchString(snap):
		err = bad("snap: which copy")
	case r.Header.Get(StreamHeader) != "1":
		err = bad("this keelOS cannot pass a download through: upgrade keelOS")
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if r.URL.Query().Get("probe") == "1" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if !bkDownMu.TryLock() {
		writeErr(w, conflict("another download is running"))
		return
	}
	defer bkDownMu.Unlock()
	if err := s.bkEnsureBase(src.Pool); err != nil {
		writeErr(w, err)
		return
	}
	dir, done, err := bkTarSnapDir(s, src.Pool+"/"+BackupDS+"/"+src.Name, snap)
	if err != nil {
		writeErr(w, notFound("no copy %s of %s: %v", snap, name, err))
		return
	}
	defer done()
	root, err := os.OpenRoot(dir)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer root.Close()
	var mf struct {
		Files []bkManifestFile `json:"files"`
	}
	mb, err := fs.ReadFile(root.FS(), bkManifest)
	if err == nil {
		err = json.Unmarshal(mb, &mf)
	}
	if err != nil {
		writeErr(w, fmt.Errorf("the copy's manifest: %v", err))
		return
	}
	s.Log.Printf("backup %s: copy %s downloaded by %q", name, snap, r.Header.Get("X-Keel-User"))
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+"-"+snap+`.tar"`)
	tw := tar.NewWriter(w)
	put := func(p string) error {
		f, err := root.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: p, Size: fi.Size(), Mode: 0o600, ModTime: fi.ModTime().Truncate(time.Second), Format: tar.FormatPAX}); err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		return err
	}
	for _, f := range mf.Files {
		if err == nil {
			err = put(f.Path)
		}
	}
	if err == nil {
		err = put(bkManifest)
	}
	if err == nil {
		err = tw.Close()
	}
	if err != nil { // the headers are out: cut the connection, so the tar ends without its manifest
		s.Log.Printf("backup %s: download of %s: %v", name, snap, err)
		panic(http.ErrAbortHandler)
	}
}
