package nas

// Moving data between two keelNAS (docs/09), mode 2 ("挑选文件"), the target side: a task
// with mode "pick". It starts in "selecting" with a keelmove- snapshot on the source (every
// read comes from it), the user browses the source's tree with sizes, picks directories and
// files and a share here (an existing one or a new one); start refuses while the source is
// still counting or when the picked size × 1.05 is more than is free. Each picked item is one
// tar stream (GET tar), checked entry by entry (no "..", nothing outside the item, owners by
// name or the task's fallback user) and unpacked by the system's tar; a broken item goes on
// from the source's list (POST tar with what is missing or differs). Then the check (§6.1),
// the changes (§6.2) and "再跑一趟" (§6.3); finish lets the source drop its snapshot.

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"keelnas/internal/sys"
)

const (
	modePick       = "pick" // MoveTask.Mode of mode 2; "" = mode 1
	pickKeep       = 1000   // entries of each class kept in the task for showing
	pickCheckFirst = 20     // mismatches listed per item
)

// MovePick is the mode-2 part of a task.
type MovePick struct {
	Dataset   string     `json:"dataset"`             // on the source
	SrcShare  *Share     `json:"src_share,omitempty"` // its share there
	Snap      string     `json:"snap"`                // the source snapshot everything is read from
	Share     string     `json:"share,omitempty"`     // here
	NewShare  bool       `json:"new_share,omitempty"` // made by this task
	Pool      string     `json:"pool,omitempty"`      // of a new share
	Target    string     `json:"target,omitempty"`    // the share's dataset here
	Owner     string     `json:"owner,omitempty"`     // files whose owner has no user here get this one
	Items     []PickItem `json:"items"`
	Selected  int64      `json:"selected"`
	Check     *PickCheck `json:"check,omitempty"`
	Changes   *mvChanges `json:"changes,omitempty"` // the last look (§6.2), lists cut to pickKeep
	Rerun     *PickRerun `json:"rerun,omitempty"`   // "再跑一趟" under way
	Runs      int        `json:"runs"`              // reruns done
	Snapshots []string   `json:"snapshots"`         // made here before a rerun changed anything
	// ACL entries left out because the person is not here (mvTarFilter), and their names
	ACLDropped      int      `json:"acl_dropped,omitempty"`
	ACLDroppedNames []string `json:"acl_dropped_names,omitempty"`
	// RerunBytes: the file contents the reruns fetched (all of them; not in the task's bytes,
	// which are the first transfer's)
	RerunBytes int64 `json:"rerun_bytes"`
}

// PickItem is one picked directory or file (a path below the dataset's root).
type PickItem struct {
	Path    string `json:"path"`
	Dir     bool   `json:"dir"`
	Size    int64  `json:"size"`
	Files   int64  `json:"files"`
	Started bool   `json:"started"`
	Open    bool   `json:"open,omitempty"` // a stream for it began and did not end well: its last file may be cut
	Done    bool   `json:"done"`
	// Bytes: how much of Size is here: file contents received (live while its stream runs);
	// after a break or a resend, what is whole here again plus what that stream brings; Size
	// once done
	Bytes   int64 `json:"bytes"`
	Resumed int   `json:"resumed"` // times it went on from the list
	Asked   int   `json:"asked"`   // entries asked for the last time it went on
}

// PickItemCheck (§6.1): did everything picked arrive as it is in the snapshot. Missing, of
// another kind or another size: problems. Entries here that the snapshot does not have (the
// folder was here before, with other files) are no problem: counted and listed apart.
type PickItemCheck struct {
	Path     string    `json:"path"`
	OK       bool      `json:"ok"`
	SrcFiles int64     `json:"src_files"`
	SrcBytes int64     `json:"src_bytes"`
	DstFiles int64     `json:"dst_files"` // of the source's entries, those here (not directories)
	DstBytes int64     `json:"dst_bytes"`
	Problems int       `json:"problems"`
	First    []moveMsg `json:"first"` // the first pickCheckFirst
	// HereOnly: files (not directories) here below the item that the snapshot does not have;
	// HereOnlyFirst: the first pickCheckFirst paths, a directory that is only here once (with "/")
	HereOnly      int64    `json:"here_only"`
	HereOnlyBytes int64    `json:"here_only_bytes"`
	HereOnlyFirst []string `json:"here_only_first"`
}

type PickCheck struct {
	Time  string          `json:"time"`
	Snap  string          `json:"snap"`
	OK    bool            `json:"ok"`
	Items []PickItemCheck `json:"items"`
}

// PickRerun: the steps of one "再跑一趟", each written down when done (it goes on after a restart).
type PickRerun struct {
	Snap       string     `json:"snap,omitempty"`        // the new source snapshot
	Changes    *mvChanges `json:"changes,omitempty"`     // old → new, whole
	TargetSnap string     `json:"target_snap,omitempty"` // made here first
	Fetched    bool       `json:"fetched"`
	Deleted    bool       `json:"deleted"`
}

func (p *MovePick) sel() []string {
	var l []string
	for _, it := range p.Items {
		l = append(l, it.Path)
	}
	return l
}

// mvTarX runs `tar -x` into dir with the (checked) stream as its input: modes, ACLs, extended
// attributes and file flags kept; owners by name (tests replace it).
var mvTarX = func(ctx context.Context, dir string, stream io.Reader) error {
	cmd := exec.CommandContext(ctx, tarCmd(), "-x", "-p", "-f", "-", "--acls", "--xattrs", "--fflags", "-C", dir)
	cmd.Stdin = stream
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("tar -x: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// tarName is an entry's name made relative and checked: not absolute, no "..", not in .zfs
// or .keelnas.
func tarName(n string) (string, error) {
	if strings.HasPrefix(n, "/") {
		return "", sys.ErrEscape
	}
	c, err := sys.CleanRel(n)
	if err != nil {
		return "", err
	}
	if first, _, _ := strings.Cut(c, "/"); first == ".zfs" || first == copyDir {
		return "", sys.ErrEscape
	}
	return c, nil
}

// tarRules: what mvTarFilter lets through and how it names owners.
type tarRules struct {
	allowed  []string       // entries must be these or below them
	users    map[string]int // user names here -> uid
	groups   map[string]int // group names here -> gid
	owner    string         // for an owner with no user here
	ownerUID int
	drops    *aclDrops   // the ACL entries left out (may be nil)
	count    func(int64) // the file contents written so far (may be nil)
}

// countWriter tells fn how much went through so far.
type countWriter struct {
	w  io.Writer
	n  *int64
	fn func(int64)
}

func (c countWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	*c.n += int64(n)
	if c.fn != nil && n > 0 {
		c.fn(*c.n)
	}
	return n, err
}

// aclDrops counts the ACL entries mvTarFilter left out; names: the people, at most 20.
type aclDrops struct {
	n     int
	names []string
}

func (d *aclDrops) add(name string) {
	if d == nil {
		return
	}
	d.n++
	if len(d.names) < 20 && !slices.Contains(d.names, name) {
		d.names = append(d.names, name)
	}
}

// mvACLKeys: the pax records libarchive (bsdtar) keeps ACLs in: NFSv4, and POSIX.1e access
// and default ACLs (not on keelNAS, cheap to treat the same way).
var mvACLKeys = []string{"SCHILY.acl.ace", "SCHILY.acl.access", "SCHILY.acl.default"}

func allDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

// fixACL rewrites one ACL record as libarchive writes it (entries separated by "," or new
// lines; NFSv4 tag:qualifier:perms:flags:type[:id], POSIX.1e tag:qualifier:perms[:id]). An
// entry for a user or group whose name is here keeps the name and gets this side's id (so a
// name that has another number here is that person here, whether tar looks at the name or
// the number); an entry whose name is not here, or that has only a number, is left out (else
// whoever gets that number here later would get the access). owner@, group@, everyone@ and
// the POSIX entries without a name (user::, group::, other::, mask::) stay as they are.
func fixACL(text string, nfs4 bool, users, groups map[string]int, d *aclDrops) string {
	sep := ","
	if !strings.Contains(text, ",") && strings.Contains(text, "\n") {
		sep = "\n"
	}
	base := 3
	if nfs4 {
		base = 5
	}
	var out []string
	for _, e := range strings.Split(text, sep) {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		f := strings.Split(e, ":")
		tag := f[0]
		ids := users
		switch tag {
		case "user", "u":
		case "group", "g":
			ids = groups
		default:
			out = append(out, e)
			continue
		}
		if len(f) < 2 || f[1] == "" {
			out = append(out, e)
			continue
		}
		name := f[1]
		id, ok := ids[name]
		if !ok || allDigits(name) || len(f) < base {
			if tag == "group" || tag == "g" {
				name = "@" + name
			}
			d.add(name)
			continue
		}
		out = append(out, strings.Join(append(f[:base:base], strconv.Itoa(id)), ":"))
	}
	return strings.Join(out, sep)
}

// mvTarFilter copies a tar stream, entry by entry, refusing the whole stream at the first
// entry that is absolute, has "..", or is outside rules.allowed (hard links too): the source
// only ever sends what was asked for. The root entry, devices and fifos are left out. An owner
// whose name is a user here keeps the name (and gets that user's uid); others become the
// fallback user; groups likewise, else the keelnas group. The other pax records (ACLs,
// extended attributes, file flags) go through as they are.
func mvTarFilter(in io.Reader, out io.Writer, ru tarRules) error {
	tr := tar.NewReader(in)
	tw := tar.NewWriter(out)
	var content int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("the tar stream: %v", err)
		}
		name, err := tarName(h.Name)
		if err != nil {
			return fmt.Errorf("refused entry %q: %v", h.Name, err)
		}
		if name == "." {
			continue
		}
		if !inSel(name, ru.allowed) {
			return fmt.Errorf("refused entry %q: outside what was asked for", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeSymlink:
		case tar.TypeDir:
			name += "/"
		case tar.TypeGNUSparse:
			h.Typeflag = tar.TypeReg
		case tar.TypeLink:
			ln, err := tarName(h.Linkname)
			if err != nil || !inSel(ln, ru.allowed) {
				return fmt.Errorf("refused hard link %q -> %q: outside what was asked for", h.Name, h.Linkname)
			}
			h.Linkname = ln
		default:
			continue
		}
		h.Name = name
		if uid, ok := ru.users[h.Uname]; ok && h.Uname != "" {
			h.Uid = uid
		} else {
			h.Uname, h.Uid = ru.owner, ru.ownerUID
		}
		if gid, ok := ru.groups[h.Gname]; ok && h.Gname != "" {
			h.Gid = gid
		} else {
			h.Gname, h.Gid = Group, GroupID
		}
		for _, k := range mvACLKeys {
			if v, ok := h.PAXRecords[k]; ok {
				if v = fixACL(v, k == "SCHILY.acl.ace", ru.users, ru.groups, ru.drops); v == "" {
					delete(h.PAXRecords, k)
				} else {
					h.PAXRecords[k] = v
				}
			}
		}
		h.Format = tar.FormatPAX
		if err := tw.WriteHeader(h); err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		if _, err := io.Copy(countWriter{tw, &content, ru.count}, tr); err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
	}
	return tw.Close()
}

// pickPeople: user and group names here.
func (s *Server) pickPeople() (map[string]int, map[string]int) {
	users, groups := map[string]int{}, map[string]int{Group: GroupID}
	if pw, err := s.pwUsers(); err == nil {
		for n, u := range pw {
			users[n] = u.UID
		}
	}
	for _, u := range s.State().Users {
		users[u.Name] = u.UID
	}
	if pg, err := s.pwGroups(); err == nil {
		for n, g := range pg {
			groups[n] = g.GID
		}
	}
	return users, groups
}

// mvLookup: the user and group names here for the tar filter (the real-ZFS test, where both
// sides are one machine, takes a user out).
var mvLookup = func(s *Server) (map[string]int, map[string]int) { return s.pickPeople() }

// pickExtract unpacks a stream from the source into dir through mvTarFilter.
func (s *Server) pickExtract(ctx context.Context, dir string, stream io.Reader, allowed []string, owner string, drops *aclDrops, count func(int64)) error {
	users, groups := mvLookup(s)
	ouid, ok := users[owner]
	if !ok {
		return fmt.Errorf("the fallback owner %s is not a user here", owner)
	}
	pr, pw := io.Pipe()
	errc := make(chan error, 1)
	go func() {
		err := mvTarX(ctx, dir, pr)
		if err != nil {
			pr.CloseWithError(err)
		} else {
			io.Copy(io.Discard, pr) // what tar did not need (the end blocks)
		}
		errc <- err
	}()
	ferr := mvTarFilter(stream, pw, tarRules{allowed: allowed, users: users, groups: groups, owner: owner, ownerUID: ouid, drops: drops, count: count})
	pw.CloseWithError(ferr)
	xerr := <-errc
	if ferr != nil {
		return ferr
	}
	return xerr
}

// pickDir is the mountpoint of the target dataset.
func (s *Server) pickDir(ds string) (string, error) {
	out, err := s.Sys.Run("", "zfs", "get", "-H", "-o", "value", "mountpoint", ds)
	mp := strings.TrimSpace(out)
	if err != nil || !strings.HasPrefix(mp, "/") {
		return "", fmt.Errorf("%s is not mounted (%s)", ds, mp)
	}
	return mp, nil
}

// pickList reads the source's list of path (P first), every line through fn; a list without
// its end line is an error. A path that is not in the snapshot (a picked item deleted on the
// source, after a rerun) has an empty list.
func (s *Server) pickList(ctx context.Context, t *MoveTask, path string, fn func(e mvListEntry) error) error {
	q := url.Values{"ds": {t.Pick.Dataset}, "snap": {t.Pick.Snap}, "path": {path}}
	resp, err := bkRequest(ctx, t.Source.backup(), "GET", "/backup/v1/list?"+q.Encode(), nil)
	if err != nil && strings.Contains(err.Error(), ": 404 ") {
		return nil
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(bufio.NewReaderSize(resp.Body, 256<<10))
	for {
		var e mvListEntry
		if err := dec.Decode(&e); err != nil {
			if err == io.EOF {
				err = errors.New("no end line")
			}
			return fmt.Errorf("the list of %s broke off: %v", path, err)
		}
		if e.End {
			if len(e.Errors) > 0 {
				s.Log.Printf("move %s: the source could not read %d entries of %s: %v", t.ID, len(e.Errors), path, e.Errors)
			}
			return nil
		}
		c, err := tarName(e.Path)
		if err != nil || !inSel(c, []string{path}) {
			return fmt.Errorf("the list of %s has %q", path, e.Path)
		}
		e.Path = c
		if err := fn(e); err != nil {
			return err
		}
	}
}

// pickNeed: the entry is not here as the source has it (missing, another kind, or a file with
// another size or modification time: the half-written one too).
func pickNeed(root *os.Root, e mvListEntry) bool {
	fi, err := root.Lstat(e.Path)
	if err != nil {
		return true
	}
	if entryType(fi.Mode()) != e.Type {
		return true
	}
	return e.Type == "file" && (fi.Size() != e.Size || fi.ModTime().Unix() != time.Unix(0, e.Mtime).Unix())
}

// pickFetch asks the source for a tar stream and unpacks it into dir; count (may be nil) gets
// the file contents written so far, the answer is all of them.
func (s *Server) pickFetch(ctx context.Context, t *MoveTask, dir, method string, q url.Values, body any, allowed []string, count func(int64)) (int64, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	resp, err := bkRequest(ctx, t.Source.backup(), method, "/backup/v1/tar?"+q.Encode(), rd)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var drops aclDrops
	var n int64
	err = s.pickExtract(ctx, dir, resp.Body, allowed, t.Pick.Owner, &drops, func(x int64) {
		n = x
		if count != nil {
			count(x)
		}
	})
	t.Pick.noteACL(t, drops)
	return n, err
}

// noteACL adds what a stream's filter left out and keeps one note about it on the task.
func (p *MovePick) noteACL(t *MoveTask, d aclDrops) {
	if d.n == 0 {
		return
	}
	p.ACLDropped += d.n
	for _, n := range d.names {
		if len(p.ACLDroppedNames) < 20 && !slices.Contains(p.ACLDroppedNames, n) {
			p.ACLDroppedNames = append(p.ACLDroppedNames, n)
		}
	}
	t.Notes = slices.DeleteFunc(t.Notes, func(n moveMsg) bool { return n.Code == "pick.acl" })
	names := strings.Join(p.ACLDroppedNames, ", ")
	if len(p.ACLDroppedNames) == 20 {
		names += "…"
	}
	t.Notes = append(t.Notes, mvMsg("pick.acl", p.ACLDropped, names))
}

// pickItem brings one picked item: the whole of it the first time, afterwards (a break, a
// restart, "resend") only what the source's list has and this side has not.
func (s *Server) pickItem(ctx context.Context, t *MoveTask, dir string, idx int, prog *mvProg) error {
	p := t.Pick
	it := &p.Items[idx]
	var last error
	for try := 0; try <= mvRetries; try++ {
		if try > 0 {
			s.Log.Printf("move %s: %s: %v; trying again", t.ID, it.Path, last)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(mvRetryWait):
			}
		}
		q := url.Values{"ds": {p.Dataset}, "snap": {p.Snap}}
		var err error
		if !it.Started {
			it.Started, it.Open, it.Bytes = true, true, 0
			s.mvPut(t)
			q.Set("path", it.Path)
			var n int64
			n, err = s.pickFetch(ctx, t, dir, "GET", q, nil, []string{it.Path}, func(x int64) { prog.at(idx, x) })
			it.Bytes = n
		} else {
			err = s.pickResume(ctx, t, dir, idx, prog)
		}
		if err == nil {
			it.Open = false
		}
		last = err
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if last != nil {
		return fmt.Errorf("%s: %v", it.Path, last)
	}
	it.Done, it.Bytes = true, it.Size
	s.mvPut(t)
	return nil
}

// pickResume compares the source's list of the item with what is here and asks only for the
// entries that are missing or differ. The item's bytes start again from the files that are
// whole here (what a broken stream sent of the others is not counted twice).
func (s *Server) pickResume(ctx context.Context, t *MoveTask, dir string, idx int, prog *mvProg) error {
	it := &t.Pick.Items[idx]
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var need []string
	var whole int64
	newestSize := map[string]int64{}
	// The file tar was writing when the stream broke looks whole: bsdtar extends a cut file to
	// its full size and sets its times (seen on FreeBSD 15.1, where the content was not the
	// source's). One stream writes its files one after the other, so that file is the one
	// written last: the regular file with the newest status change time is asked for again
	// (when the break fell between two files this sends one whole file a second time).
	var newest []string
	var newestC int64
	if err := s.pickList(ctx, t, it.Path, func(e mvListEntry) error {
		if e.Type == "other" {
			return nil
		}
		if pickNeed(root, e) {
			need = append(need, e.Path)
			return nil
		}
		if e.Type == "file" {
			whole += e.Size
		}
		if e.Type == "file" && it.Open {
			if fi, err := root.Lstat(e.Path); err == nil {
				switch c := sys.Ctime(fi); {
				case c > newestC:
					newest, newestC = []string{e.Path}, c
					clear(newestSize)
					newestSize[e.Path] = e.Size
				case c == newestC:
					newest = append(newest, e.Path)
					newestSize[e.Path] = e.Size
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	need = append(need, newest...)
	for _, n := range newestSize {
		whole -= n
	}
	it.Resumed++
	it.Asked = len(need)
	it.Bytes = whole
	prog.at(idx, whole)
	s.mvPut(t)
	s.Log.Printf("move %s: %s goes on: %d entries missing or different", t.ID, it.Path, len(need))
	if len(need) == 0 {
		return nil
	}
	it.Open = true // written down before the stream: a restart in the middle knows too
	s.mvPut(t)
	q := url.Values{"ds": {t.Pick.Dataset}, "snap": {t.Pick.Snap}}
	n, err := s.pickFetch(ctx, t, dir, "POST", q, mvTarBody{Paths: need}, []string{it.Path}, func(x int64) { prog.at(idx, whole+x) })
	it.Bytes = whole + n
	return err
}

// pickCheckItem (§6.1) compares the item here with the source's list, entry by entry (path,
// kind, size of files); what is here and not in the snapshot is counted apart, not a problem
// (a folder that was here before keeps its other files, and a rerun never deletes them).
func (s *Server) pickCheckItem(ctx context.Context, t *MoveTask, dir string, it PickItem) (PickItemCheck, error) {
	c := PickItemCheck{Path: it.Path, First: []moveMsg{}, HereOnlyFirst: []string{}}
	problem := func(code string, a ...any) {
		c.Problems++
		if len(c.First) < pickCheckFirst {
			c.First = append(c.First, mvMsg(code, a...))
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return c, err
	}
	defer root.Close()
	seen := map[string]bool{}
	if err := s.pickList(ctx, t, it.Path, func(e mvListEntry) error {
		seen[e.Path] = true
		if e.Type != "dir" {
			c.SrcFiles++
			c.SrcBytes += e.Size
		}
		if e.Type == "other" {
			return nil // never sent
		}
		fi, err := root.Lstat(e.Path)
		switch {
		case err != nil:
			problem("check.missing", e.Path)
			return nil
		case entryType(fi.Mode()) != e.Type:
			problem("check.type", e.Path, entryType(fi.Mode()), e.Type)
		case e.Type == "file" && fi.Size() != e.Size:
			problem("check.size", e.Path, fi.Size(), e.Size)
		}
		if !fi.IsDir() {
			c.DstFiles++
			c.DstBytes += fi.Size()
		}
		return nil
	}); err != nil {
		return c, err
	}
	clean, fi, err := pickRel(root, it.Path, true)
	if err == nil && fi.IsDir() {
		onlyDir := "" // the last directory that is only here: what is below it is not listed again
		sys.WalkTree(filepath.Join(dir, clean), nil, func(_ *os.Root, e sys.TreeEntry) error {
			p := pathpkg.Join(clean, e.Rel)
			if seen[p] {
				return nil
			}
			if !e.Info.IsDir() {
				c.HereOnly++
				c.HereOnlyBytes += e.Info.Size()
			}
			if onlyDir != "" && inSel(p, []string{onlyDir}) {
				return nil
			}
			if e.Info.IsDir() {
				onlyDir = p
			}
			if len(c.HereOnlyFirst) < pickCheckFirst {
				if e.Info.IsDir() {
					p += "/"
				}
				c.HereOnlyFirst = append(c.HereOnlyFirst, p)
			}
			return nil
		})
	}
	c.OK = c.Problems == 0
	return c, nil
}

func (s *Server) pickCheck(ctx context.Context, t *MoveTask, dir string) error {
	ck := &PickCheck{Time: s.now().Format(time.RFC3339), Snap: t.Pick.Snap, OK: true, Items: []PickItemCheck{}}
	for _, it := range t.Pick.Items {
		c, err := s.pickCheckItem(ctx, t, dir, it)
		if err != nil {
			return fmt.Errorf("check %s: %v", it.Path, err)
		}
		ck.OK = ck.OK && c.OK
		ck.Items = append(ck.Items, c)
	}
	t.Pick.Check = ck
	return nil
}

// pickMakeShare makes the new share (lists: the source share's names that exist here, else
// the fallback owner).
func (s *Server) pickMakeShare(t *MoveTask) error {
	p := t.Pick
	st := s.State()
	if sh := st.Share(p.Share); sh != nil {
		p.Target = sh.Dataset
		return nil
	}
	rw, ro := []string{}, []string{}
	if p.SrcShare != nil {
		for _, n := range p.SrcShare.RW {
			if st.Principal(n) {
				rw = append(rw, n)
			}
		}
		for _, n := range p.SrcShare.RO {
			if st.Principal(n) && !slices.Contains(rw, n) {
				ro = append(ro, n)
			}
		}
	}
	if len(rw)+len(ro) == 0 {
		rw = []string{p.Owner}
	}
	b, _ := json.Marshal(map[string]any{"name": p.Share, "pool": p.Pool, "rw": rw, "ro": ro})
	req, _ := http.NewRequest("POST", "/v1/shares", bytes.NewReader(b))
	if _, err := s.postShare(req); err != nil {
		return fmt.Errorf("share %s: %v", p.Share, err)
	}
	sh := s.State().Share(p.Share)
	if sh == nil {
		return fmt.Errorf("share %s was not made", p.Share)
	}
	p.Target = sh.Dataset
	s.Log.Printf("move %s: made share %s (%s)", t.ID, sh.Name, sh.Dataset)
	return nil
}

// pickRelease lets the source drop the task's snapshots (errors go into the notes).
func (s *Server) pickRelease(ctx context.Context, t *MoveTask) {
	p := t.Pick
	for _, sn := range []*string{&p.Snap, rerunSnap(p)} {
		if sn == nil || *sn == "" {
			continue
		}
		q := url.Values{"ds": {p.Dataset}, "snap": {*sn}}
		if err := mvCall(ctx, t.Source.backup(), "DELETE", "/backup/v1/snapshot?"+q.Encode(), nil, nil); err != nil {
			t.Notes = append(t.Notes, mvMsg("note.srckept", p.Dataset, *sn, err))
		}
		*sn = ""
	}
}

func rerunSnap(p *MovePick) *string {
	if p.Rerun == nil {
		return nil
	}
	return &p.Rerun.Snap
}

// cutChanges is a copy with at most pickKeep entries per class (for the task and the page).
func cutChanges(c *mvChanges) *mvChanges {
	x := *c
	for _, cl := range []*mvChangeClass{&x.Added, &x.Modified, &x.Deleted, &x.MovedOut} {
		if len(cl.Entries) > pickKeep {
			cl.Entries, cl.More = slices.Clone(cl.Entries[:pickKeep]), true
		}
	}
	return &x
}

// pickChanges asks the source what changed in the selection since snap (to toSnap, "" = now).
func (s *Server) pickChanges(ctx context.Context, t *MoveTask, snap, toSnap string) (*mvChanges, error) {
	q := url.Values{"ds": {t.Pick.Dataset}, "snap": {snap}}
	if toSnap != "" {
		q.Set("to", toSnap)
	}
	var c mvChanges
	if err := mvCall(ctx, t.Source.backup(), "POST", "/backup/v1/changes?"+q.Encode(), map[string]any{"sel": t.Pick.sel()}, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// pickRerun (§6.3 "再跑一趟"): a new source snapshot, what changed from the old one to it, a
// snapshot here before anything is changed, the added and modified entries fetched, the
// deleted and moved-out ones deleted here, the old source snapshot dropped.
func (s *Server) pickRerun(ctx context.Context, t *MoveTask, dir string, prog *mvProg) error {
	p, r := t.Pick, t.Pick.Rerun
	src := t.Source.backup()
	if r.Snap == "" {
		t.Phase = "snapshot"
		var out struct {
			Snap string `json:"snap"`
		}
		if err := mvCall(ctx, src, "POST", "/backup/v1/snapshot", map[string]string{"ds": p.Dataset, "task": t.ID}, &out); err != nil {
			return fmt.Errorf("new snapshot of %s: %v", p.Dataset, err)
		}
		r.Snap = out.Snap
		s.mvPut(t)
	}
	if r.Changes == nil {
		t.Phase = "changes"
		c, err := s.pickChanges(ctx, t, p.Snap, r.Snap)
		if err != nil {
			return fmt.Errorf("changes: %v", err)
		}
		r.Changes = c
		s.mvPut(t)
	}
	if r.TargetSnap == "" {
		t.Phase = "target snapshot"
		name := SnapName(s.now())
		if !s.snapsOf(p.Target)[name] { // one made this second already: that one is it
			if err := s.takeSnapshot(p.Target, name, "manual"); err != nil {
				return fmt.Errorf("snapshot here before the rerun: %v", err)
			}
		}
		r.TargetSnap = name
		p.Snapshots = append(p.Snapshots, p.Target+"@"+name)
		s.mvPut(t)
	}
	sel := p.sel()
	c := r.Changes
	if !r.Fetched {
		t.Phase = "transfer"
		var body mvTarBody
		for _, e := range c.Added.Entries {
			if e.Tree {
				body.Trees = append(body.Trees, e.Path)
			} else {
				body.Paths = append(body.Paths, e.Path)
			}
		}
		for _, e := range c.Modified.Entries {
			body.Paths = append(body.Paths, e.Path)
		}
		if len(body.Paths)+len(body.Trees) > 0 {
			var last error
			base := p.RerunBytes // a broken try's bytes are not counted (the whole list again)
			for try := 0; try <= mvRetries; try++ {
				if try > 0 {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(mvRetryWait):
					}
				}
				prog.rerun.Store(base)
				var n int64
				n, last = s.pickFetch(ctx, t, dir, "POST", url.Values{"ds": {p.Dataset}, "snap": {r.Snap}}, body, sel, func(x int64) { prog.rerun.Store(base + x) })
				p.RerunBytes = base + n
				if last == nil || ctx.Err() != nil {
					break
				}
			}
			if last != nil {
				return fmt.Errorf("rerun: %v", last)
			}
		}
		r.Fetched = true
		s.mvPut(t)
	}
	if !r.Deleted {
		t.Phase = "delete"
		again := map[string]bool{}
		for _, e := range c.Added.Entries {
			again[e.Path] = true
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		for _, e := range slices.Concat(c.Deleted.Entries, c.MovedOut.Entries) {
			clean, err := tarName(e.Path)
			if err != nil || clean == "." || !inSel(clean, sel) || again[clean] {
				continue
			}
			if _, _, err := pickRel(root, clean, true); err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					t.Notes = append(t.Notes, mvMsg("pick.notdeleted", clean, err))
				}
				continue
			}
			if err := root.RemoveAll(clean); err != nil {
				t.Notes = append(t.Notes, mvMsg("pick.notdeleted", clean, err))
			}
		}
		root.Close()
		r.Deleted = true
		s.mvPut(t)
	}
	old := p.Snap
	q := url.Values{"ds": {p.Dataset}, "snap": {old}}
	if err := mvCall(ctx, src, "DELETE", "/backup/v1/snapshot?"+q.Encode(), nil, nil); err != nil {
		t.Notes = append(t.Notes, mvMsg("note.srckept", p.Dataset, old, err))
	}
	p.Snap, p.Rerun, p.Changes = r.Snap, nil, nil
	p.Runs++
	s.mvPut(t)
	s.Log.Printf("move %s: rerun %d: %d added, %d modified, %d deleted, %d moved out", t.ID, p.Runs, c.Added.Count, c.Modified.Count, c.Deleted.Count, c.MovedOut.Count)
	return nil
}

// pickRun is mvRun for mode 2: the share (when new), the items (or a rerun), the check.
func (s *Server) pickRun(ctx context.Context, t *MoveTask, prog *mvProg) {
	p := t.Pick
	fail := func(err error) { s.mvFailed(t, err) }
	if p.Target == "" {
		t.Phase = "share"
		if err := s.pickMakeShare(t); err != nil {
			fail(err)
			return
		}
		s.mvPut(t)
	}
	dir, err := s.pickDir(p.Target)
	if err != nil {
		fail(err)
		return
	}
	if p.Rerun != nil {
		if err := s.pickRerun(ctx, t, dir, prog); err != nil {
			fail(err)
			return
		}
	} else {
		t.Phase = "transfer"
		for i := range p.Items {
			if p.Items[i].Done {
				continue
			}
			if err := s.pickItem(ctx, t, dir, i, prog); err != nil {
				fail(err)
				return
			}
		}
	}
	t.Phase = "check"
	if err := s.pickCheck(ctx, t, dir); err != nil {
		fail(err)
		return
	}
	t.State, t.Phase = "received", ""
	s.mvPut(t)
	s.Log.Printf("move %s: %d items here, %d bytes, check ok %v", t.ID, len(p.Items), t.Bytes, p.Check.OK)
}

// ---- the plan ----

type pickReq struct {
	Paths []string `json:"paths"`
	Share string   `json:"share"` // here: an existing share, or a new one (default: the source's share name)
	Pool  string   `json:"pool"`  // of a new share
	Owner string   `json:"owner"` // for files whose owner has no user here
}

type pickPlan struct {
	OK       bool          `json:"ok"`
	Share    string        `json:"share"`
	NewShare bool          `json:"new_share"`
	Pool     string        `json:"pool,omitempty"`
	Target   string        `json:"target,omitempty"`
	Owner    string        `json:"owner"`
	Items    []PickItem    `json:"items"`
	Selected int64         `json:"selected"`
	Need     int64         `json:"need"`
	Free     int64         `json:"free"`
	Missing  int64         `json:"missing"`
	Counting bool          `json:"counting"`
	Problems []moveProblem `json:"problems"`
	Notes    []moveMsg     `json:"notes"`
}

// needPick: what must be free for a selection (docs/09 §5.1: 5 % more).
func needPick(sel int64) int64 { return sel + sel/20 }

// pickPlanFor checks a selection: the paths exist in the source snapshot, their sizes are
// counted, the share here, the fallback owner, the space.
func (s *Server) pickPlanFor(ctx context.Context, t *MoveTask, req pickReq) (*pickPlan, error) {
	p := t.Pick
	st := s.State()
	pl := &pickPlan{Items: []PickItem{}, Problems: []moveProblem{}, Notes: []moveMsg{}}
	prob := func(kind, item, code string, a ...any) {
		pl.Problems = append(pl.Problems, mkProblem(kind, item, mvMsg(code, a...)))
	}
	// the selection: clean, no doubles, nothing below another picked one
	var paths []string
	for _, x := range req.Paths {
		c, err := tarName(x)
		if err != nil || c == "." {
			prob("item", x, "pick.badpath", strconv.Quote(x))
			continue
		}
		paths = append(paths, c)
	}
	sort.Strings(paths)
	paths = slices.Compact(paths)
	var sel []string
	for _, x := range paths {
		if !inSel(x, sel) {
			sel = append(sel, x)
		}
	}
	if len(sel) == 0 && len(pl.Problems) == 0 {
		prob("item", "", "pick.nothing")
	}
	// sizes: one tree call per parent
	byParent := map[string][]string{}
	for _, x := range sel {
		byParent[pathpkg.Dir(x)] = append(byParent[pathpkg.Dir(x)], x)
	}
	found := map[string]PickItem{}
	for parent, l := range byParent {
		var tr struct {
			Entries []mvTreeEntry `json:"entries"`
		}
		q := url.Values{"ds": {p.Dataset}, "snap": {p.Snap}, "path": {strings.TrimPrefix(parent, ".")}}
		if err := mvCall(ctx, t.Source.backup(), "GET", "/backup/v1/tree?"+q.Encode(), nil, &tr); err != nil {
			for _, x := range l {
				prob("item", x, "pick.tree", x, err)
			}
			continue
		}
		for _, e := range tr.Entries {
			x := pathpkg.Join(parent, e.Name)
			if !slices.Contains(l, x) {
				continue
			}
			it := PickItem{Path: x, Dir: e.Dir && !e.Link, Size: e.Size, Files: 1}
			if it.Dir {
				switch {
				case e.Counting || e.TreeSize == nil:
					pl.Counting = true
				default:
					it.Size, it.Files = *e.TreeSize, *e.TreeFiles
				}
			}
			found[x] = it
		}
	}
	for _, x := range sel {
		it, ok := found[x]
		if !ok {
			if !slices.ContainsFunc(pl.Problems, func(m moveProblem) bool { return m.Item == x }) {
				prob("item", x, "pick.unknown", x)
			}
			continue
		}
		pl.Items = append(pl.Items, it)
		pl.Selected += it.Size
	}
	if pl.Counting {
		prob("counting", "", "pick.counting")
	}
	// the share here
	pl.Share = req.Share
	if pl.Share == "" && p.SrcShare != nil {
		pl.Share = p.SrcShare.Name
	}
	if pl.Share == "" {
		pl.Share = p.Dataset[strings.LastIndexByte(p.Dataset, '/')+1:]
	}
	var free int64
	if sh := st.Share(pl.Share); sh != nil {
		pl.Target = sh.Dataset
		free = s.poolFree(sh.Dataset)
		if req.Owner == "" {
			for _, n := range slices.Concat(sh.RW, sh.Managers) {
				if !strings.HasPrefix(n, "@") {
					req.Owner = n
					break
				}
			}
		}
		if dir, err := s.pickDir(sh.Dataset); err != nil {
			prob("share", pl.Share, "pick.sharebad", pl.Share, err)
		} else if root, err := os.OpenRoot(dir); err == nil {
			for _, it := range pl.Items {
				if _, err := root.Lstat(it.Path); err == nil {
					pl.Notes = append(pl.Notes, mvMsg("pick.over", it.Path, pl.Share))
				}
			}
			root.Close()
		}
	} else {
		pl.NewShare = true
		if !ValidName(pl.Share) || slices.Contains(reservedShares, pl.Share) {
			prob("share", pl.Share, "pick.sharename", strconv.Quote(pl.Share))
		}
		pl.Pool = req.Pool
		if pl.Pool == "" && len(st.Pools) > 0 {
			pl.Pool = st.Pools[0].Name
		}
		if st.Pool(pl.Pool) == nil {
			prob("share", pl.Share, "pick.nopool", strconv.Quote(pl.Pool))
		} else {
			free = s.poolFree(pl.Pool)
			if _, ok := s.datasets()[LegacyDataset(pl.Pool, pl.Share)]; ok {
				prob("dataset", pl.Share, "pick.dsexists", LegacyDataset(pl.Pool, pl.Share))
			}
		}
		if req.Owner == "" && p.SrcShare != nil {
			for _, n := range p.SrcShare.RW {
				if !strings.HasPrefix(n, "@") && st.Principal(n) {
					req.Owner = n
					break
				}
			}
		}
	}
	pl.Owner = req.Owner
	users, _ := s.pickPeople()
	if pl.Owner == "" {
		prob("owner", "", "pick.noowner")
	} else if _, ok := users[pl.Owner]; !ok || !st.Principal(pl.Owner) {
		prob("owner", pl.Owner, "pick.ownerbad", pl.Owner)
	}
	// space
	pl.Free, pl.Need = free, needPick(pl.Selected)
	if pl.Need > pl.Free {
		pl.Missing = pl.Need - pl.Free
		prob("space", pl.Share, "pick.space", humanBytes(pl.Selected), humanBytes(pl.Need), humanBytes(pl.Free), humanBytes(pl.Missing))
	}
	pl.OK = len(pl.Problems) == 0
	return pl, nil
}

// ---- API ----

// mvEdit changes a task that is not running and saves it.
func (s *Server) mvEdit(id string, f func(t *MoveTask) error) error {
	s.mv.mu.Lock()
	defer s.mv.mu.Unlock()
	s.mvLoad()
	for _, t := range s.mv.tasks {
		if t.ID != id {
			continue
		}
		if s.mv.done[id] != nil {
			return conflict("move %s is running", id)
		}
		if err := f(t); err != nil {
			return err
		}
		t.Updated = s.now().Format(time.RFC3339)
		s.mvSaveLocked()
		return nil
	}
	return notFound("no move %s", id)
}

func (s *Server) pickTask(id string) (*MoveTask, error) {
	t := s.mvGet(id)
	if t == nil {
		return nil, notFound("no move %s", id)
	}
	if t.Mode != modePick {
		return nil, conflict("move %s takes whole datasets (mode 1)", id)
	}
	return t, nil
}

// POST /v1/moves/pick {"token", "dataset"}: a mode-2 task, "selecting": the source snapshot is
// made and starts being counted; the answer has the task and the top of the tree.
func (s *Server) postMovePick(r *http.Request) (any, error) {
	var req struct {
		Token   string `json:"token"`
		Dataset string `json:"dataset"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	host, port, sec, pin, err := ParsePullToken(req.Token)
	if err != nil {
		return nil, bad("%v", err)
	}
	src := MoveSource{Host: host, Port: port, Secret: sec, Pin: pin}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	in, err := mvGetInfo(ctx, src.backup())
	if err != nil {
		return nil, &apiError{http.StatusBadGateway, "the source does not answer as it should: " + err.Error()}
	}
	src.Name, src.Version = in.Name, in.Version
	var d *mvDS
	for i := range in.Datasets {
		if in.Datasets[i].Name == req.Dataset {
			d = &in.Datasets[i]
		}
	}
	if d == nil {
		return nil, notFound("the source has no dataset %s to take", req.Dataset)
	}
	if d.Type != "filesystem" {
		return nil, bad("%s is a volume: files are picked from shares", d.Name)
	}
	p := &MovePick{Dataset: d.Name, Items: []PickItem{}, Snapshots: []string{}}
	for _, sh := range in.Shares {
		if sh.Name == d.Share {
			p.SrcShare = &sh
		}
	}
	b := make([]byte, 4)
	rand.Read(b)
	t := &MoveTask{ID: hex.EncodeToString(b), Mode: modePick, State: "selecting", Created: s.now().Format(time.RFC3339), Source: src, Pick: p,
		Users: []User{}, Groups: []mvGroup{}, Shares: []Share{}, LUNs: []LUN{}, PasswordsNeeded: []string{}, Notes: []moveMsg{}}
	var out struct {
		Snap string `json:"snap"`
	}
	if err := mvCall(ctx, src.backup(), "POST", "/backup/v1/snapshot", map[string]string{"ds": d.Name, "task": t.ID}, &out); err != nil {
		return nil, &apiError{http.StatusBadGateway, "snapshot on the source: " + err.Error()}
	}
	p.Snap = out.Snap
	s.mvPut(t)
	s.Log.Printf("move %s: picking files from %s on %s (%s)", t.ID, d.Name, src.Name, p.Snap)
	var tree map[string]any // also starts the counting
	q := url.Values{"ds": {d.Name}, "snap": {p.Snap}}
	mvCall(ctx, src.backup(), "GET", "/backup/v1/tree?"+q.Encode(), nil, &tree)
	return map[string]any{"move": moveView(s.mvGet(t.ID)), "tree": tree}, nil
}

// GET /v1/moves/{id}/tree?path=P: the source snapshot's directory, with sizes.
func (s *Server) getMoveTree(r *http.Request) (any, error) {
	t, err := s.pickTask(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if t.Pick.Snap == "" {
		return nil, conflict("move %s has no source snapshot any more", t.ID)
	}
	q := url.Values{"ds": {t.Pick.Dataset}, "snap": {t.Pick.Snap}, "path": {r.URL.Query().Get("path")}}
	var out map[string]any
	if err := mvCall(r.Context(), t.Source.backup(), "GET", "/backup/v1/tree?"+q.Encode(), nil, &out); err != nil {
		return nil, &apiError{http.StatusBadGateway, err.Error()}
	}
	return out, nil
}

// POST /v1/moves/{id}/plan {"paths", "share", "pool", "owner"}: the checks, nothing changed.
func (s *Server) postMovePickPlan(r *http.Request) (any, error) {
	t, err := s.pickTask(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	var req pickReq
	if err := decodeBig(r, &req); err != nil {
		return nil, err
	}
	return s.pickPlanFor(r.Context(), t, req)
}

// pickStart: "selecting" → running with the selection (409 with the reasons when it may not).
func (s *Server) pickStart(r *http.Request, t *MoveTask) error {
	var req pickReq
	if err := decodeBig(r, &req); err != nil {
		return err
	}
	for _, x := range s.mvList() {
		if x.ID != t.ID && (x.State == "running" || x.Running) {
			return conflict("move %s is running: one at a time", x.ID)
		}
	}
	pl, err := s.pickPlanFor(r.Context(), t, req)
	if err != nil {
		return err
	}
	if !pl.OK {
		return conflict("the move cannot start: %s", problemTexts(pl.Problems))
	}
	return s.mvEdit(t.ID, func(x *MoveTask) error {
		if x.State != "selecting" {
			return conflict("move %s is %s", x.ID, x.State)
		}
		p := x.Pick
		p.Items, p.Selected, p.Share, p.NewShare, p.Pool, p.Target, p.Owner = pl.Items, pl.Selected, pl.Share, pl.NewShare, pl.Pool, pl.Target, pl.Owner
		x.Estimate, x.State = pl.Selected, "running"
		x.Notes = append(x.Notes, pl.Notes...)
		x.Notes = append(x.Notes, mvMsg("pick.keep"))
		return nil
	})
}

// POST /v1/moves/{id}/check: check again (§6.1).
func (s *Server) postMoveCheck(r *http.Request) (any, error) {
	t, err := s.pickTask(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if t.Running || t.State != "received" {
		return nil, conflict("move %s is %s", t.ID, t.State)
	}
	dir, err := s.pickDir(t.Pick.Target)
	if err != nil {
		return nil, err
	}
	if err := s.pickCheck(r.Context(), t, dir); err != nil {
		return nil, &apiError{http.StatusBadGateway, err.Error()}
	}
	ck := t.Pick.Check
	if err := s.mvEdit(t.ID, func(x *MoveTask) error { x.Pick.Check = ck; return nil }); err != nil {
		return nil, err
	}
	return moveView(s.mvGet(t.ID)), nil
}

// GET /v1/moves/{id}/changes: what changed on the source since its snapshot (§6.2), in the
// four classes; kept in the task with at most pickKeep entries each.
func (s *Server) getMoveChanges(r *http.Request) (any, error) {
	t, err := s.pickTask(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if t.Running || t.State != "received" {
		return nil, conflict("move %s is %s", t.ID, t.State)
	}
	c, err := s.pickChanges(r.Context(), t, t.Pick.Snap, "")
	if err != nil {
		return nil, &apiError{http.StatusBadGateway, err.Error()}
	}
	cc := cutChanges(c)
	if err := s.mvEdit(t.ID, func(x *MoveTask) error { x.Pick.Changes = cc; return nil }); err != nil {
		return nil, err
	}
	return map[string]any{"same": c.none(), "changes": cc}, nil
}

// POST /v1/moves/{id}/rerun: "再跑一趟".
func (s *Server) postMoveRerun(r *http.Request) (any, error) {
	id := r.PathValue("id")
	if _, err := s.pickTask(id); err != nil {
		return nil, err
	}
	if err := s.mvEdit(id, func(x *MoveTask) error {
		if x.State != "received" {
			return conflict("move %s is %s: a rerun follows a finished transfer", id, x.State)
		}
		x.Pick.Rerun, x.State, x.Error = &PickRerun{}, "running", ""
		return nil
	}); err != nil {
		return nil, err
	}
	if err := s.mvStart(id); err != nil {
		return nil, err
	}
	return moveView(s.mvGet(id)), nil
}

// POST /v1/moves/{id}/resend {"path"}: one item again (what its list has and this side has not).
func (s *Server) postMoveResend(r *http.Request) (any, error) {
	id := r.PathValue("id")
	if _, err := s.pickTask(id); err != nil {
		return nil, err
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if err := s.mvEdit(id, func(x *MoveTask) error {
		if x.State != "received" && x.State != "failed" {
			return conflict("move %s is %s", id, x.State)
		}
		for i := range x.Pick.Items {
			if it := &x.Pick.Items[i]; it.Path == req.Path {
				it.Done, it.Started, x.State, x.Error = false, true, "running", ""
				return nil
			}
		}
		return notFound("move %s has no item %s", id, req.Path)
	}); err != nil {
		return nil, err
	}
	if err := s.mvStart(id); err != nil {
		return nil, err
	}
	return moveView(s.mvGet(id)), nil
}

// pickFinish ("结束" / "就这样"): the source drops its snapshot; the task stays as a record.
func (s *Server) pickFinish(ctx context.Context, t *MoveTask) (*MoveTask, error) {
	if t.Running || t.State != "received" {
		return nil, conflict("move %s is %s: finish follows the transfer", t.ID, t.State)
	}
	s.pickRelease(ctx, t)
	t.State, t.Finished = "done", s.now().Format(time.RFC3339)
	s.mvPut(t)
	s.Log.Printf("move %s: finished", t.ID)
	return t, nil
}
