package nas

// "搬完后改属主" for mode 1 (docs/09 §4.1 step 6, §11.9): two keelNAS number their local users
// and groups independently, so `zfs send` (numeric owners) brings files whose numbers are
// somebody else here. With remap the plan maps every source user and group to its number
// here (a user of the same name keeps its number here; one not here yet is made with the
// source's number when that is free, else with a free one), and "finish" first walks every
// received file system (phase "remapping"): owners (lchown) and the NFSv4 ACL entries
// user:N / group:N are changed from the ORIGINAL numbers in one step, so a map that is a
// permutation (2001→2002, 2002→2001) is applied exactly once. Before a dataset is walked it
// gets the snapshot keelmove-remap-<task>; a walk that was cut off (keelnasd restarted, a
// failure) is rolled back to it and walked again; a dataset that is done is marked in the
// task file before its snapshot goes. keelAuth users and groups are never remapped.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"keelnas/internal/sys"
)

// mvIDMap is one user's or group's number on the source and here.
type mvIDMap struct {
	Name string `json:"name"`
	From int    `json:"from"` // on the source (what the received files carry)
	To   int    `json:"to"`   // here
	New  bool   `json:"new"`  // made by the move (else a user or group that is here already)
}

// MoveRemap is the map a task applies after the move (identity entries are left out).
type MoveRemap struct {
	Users  []mvIDMap `json:"users"`
	Groups []mvIDMap `json:"groups"`
}

func (m *MoveRemap) empty() bool { return m == nil || len(m.Users)+len(m.Groups) == 0 }

func (m *MoveRemap) maps() (users, groups map[int]int) {
	users, groups = map[int]int{}, map[int]int{}
	for _, x := range m.Users {
		users[x.From] = x.To
	}
	for _, x := range m.Groups {
		groups[x.From] = x.To
	}
	return users, groups
}

// mvItemRemap is one file system's walk.
type mvItemRemap struct {
	State  string `json:"state"`  // "" (not yet), walking, done
	Files  int64  `json:"files"`  // entries walked (live while walking)
	Total  int64  `json:"total"`  // the dataset's objects (statfs), an estimate; 0 = not known
	Owners int64  `json:"owners"` // entries whose owner or group was changed
	ACLs   int64  `json:"acls"`   // entries whose ACL was rewritten
	Redone int    `json:"redone"` // walks rolled back and begun again
}

// remapSnap is the snapshot a dataset gets before its walk.
func remapSnap(task string) string { return MovePrefix + "remap-" + task }

// ---- the plan ----

// movePeople: the source's users and groups here. Without remap a number that is somebody
// else here refuses the move (zfs send carries the numbers); with remap it goes into p.Remap.
// keelAuth users and groups are never remapped (both sides have keelAuth's numbers).
func (s *Server) movePeople(in *mvInfo, p *movePlan, remap bool, prob func(kind, item, code string, a ...any)) {
	st := s.State()
	users := map[string]int{}
	if pw, err := s.pwUsers(); err == nil {
		for _, u := range pw {
			users[u.Name] = u.UID
		}
	}
	for _, u := range st.Users {
		users[u.Name] = u.UID
	}
	groups := map[string]int{}
	if pg, err := s.pwGroups(); err == nil {
		for _, g := range pg {
			groups[g.Name] = g.GID
		}
	}
	holders := func(m map[string]int, id int) []string {
		var l []string
		for n, x := range m {
			if x == id {
				l = append(l, n)
			}
		}
		sort.Strings(l)
		return l
	}
	rm := &MoveRemap{Users: []mvIDMap{}, Groups: []mvIDMap{}}
	known := map[string]bool{}
	// users: first those that keep a number (here already, or a free source number), then
	// those that need a free one, so a free one never takes a number somebody keeps
	takenU := map[int]bool{}
	for _, id := range users {
		takenU[id] = true
	}
	for _, u := range in.Users {
		takenU[u.UID] = true // a number of the source's stays clear of the new ones
	}
	var needU []mvUser
	for _, u := range in.Users {
		if have, ok := users[u.Name]; ok {
			switch {
			case have == u.UID:
			case u.Kind != "local":
				prob("uid", u.Name, "uid.kaname", u.Name, u.UID, have)
			case remap:
				rm.Users = append(rm.Users, mvIDMap{Name: u.Name, From: u.UID, To: have})
			default:
				prob("uid", u.Name, "uid.name", u.Name, u.UID, have)
			}
			known[u.Name] = true
			continue
		}
		if hs := holders(users, u.UID); len(hs) > 0 {
			switch {
			case u.Kind != "local":
				prob("uid", u.Name, "uid.kaid", u.UID, u.Name, strings.Join(hs, ", "))
			case remap:
				needU = append(needU, u)
			default:
				prob("uid", u.Name, "uid.id", u.UID, u.Name, strings.Join(hs, ", "))
			}
			continue
		}
		if u.Kind == "local" {
			p.Users = append(p.Users, User{Name: u.Name, UID: u.UID})
			p.PasswordsNeeded = append(p.PasswordsNeeded, u.Name)
			known[u.Name] = true
		} else {
			p.Notes = append(p.Notes, mvMsg("note.keelauthuser", u.Name, u.UID))
		}
	}
	for _, u := range needU {
		id := st.NextUID(takenU)
		takenU[id] = true
		rm.Users = append(rm.Users, mvIDMap{Name: u.Name, From: u.UID, To: id, New: true})
		p.Users = append(p.Users, User{Name: u.Name, UID: id})
		p.PasswordsNeeded = append(p.PasswordsNeeded, u.Name)
		known[u.Name] = true
	}
	takenG := map[int]bool{}
	for _, id := range groups {
		takenG[id] = true
	}
	for _, g := range in.Groups {
		takenG[g.GID] = true
	}
	var needG []mvGroup
	for _, g := range in.Groups {
		if have, ok := groups[g.Name]; ok {
			switch {
			case have == g.GID:
			case g.Kind != "local":
				prob("gid", g.Name, "gid.kaname", g.Name, g.GID, have)
			case remap:
				rm.Groups = append(rm.Groups, mvIDMap{Name: g.Name, From: g.GID, To: have})
			default:
				prob("gid", g.Name, "gid.name", g.Name, g.GID, have)
			}
			known["@"+g.Name] = true
			continue
		}
		if hs := holders(groups, g.GID); len(hs) > 0 {
			switch {
			case g.Kind != "local":
				prob("gid", g.Name, "gid.kaid", g.GID, g.Name, strings.Join(hs, ", "))
			case remap:
				needG = append(needG, g)
			default:
				prob("gid", g.Name, "gid.id", g.GID, g.Name, strings.Join(hs, ", "))
			}
			continue
		}
		if g.Kind == "local" {
			p.Groups = append(p.Groups, g)
			known["@"+g.Name] = true
		} else {
			p.Notes = append(p.Notes, mvMsg("note.keelauthgrp", g.Name, g.GID))
		}
	}
	for _, g := range needG {
		id := GroupID + 1
		for takenG[id] {
			id++
		}
		takenG[id] = true
		rm.Groups = append(rm.Groups, mvIDMap{Name: g.Name, From: g.GID, To: id, New: true})
		p.Groups = append(p.Groups, mvGroup{Name: g.Name, GID: id, Kind: g.Kind})
		known["@"+g.Name] = true
	}
	for _, sh := range p.Shares {
		var unknown []string
		for _, n := range slices.Concat(sh.RW, sh.RO, sh.Managers) {
			if !known[n] && !st.Principal(n) {
				unknown = append(unknown, n)
			}
		}
		if len(unknown) > 0 {
			p.Notes = append(p.Notes, mvMsg("note.unknownnames", sh.Name, strings.Join(unknown, ", ")))
		}
	}
	sort.Strings(p.PasswordsNeeded)
	if remap {
		p.Remap = rm
	}
	// remap_possible: there are people problems and remap takes all of them away (none is
	// keelAuth's); or remap is on and has something to do
	clash, ka := 0, false
	for _, x := range p.Problems {
		switch x.Code {
		case "uid.name", "uid.id", "gid.name", "gid.id":
			clash++
		case "uid.kaname", "uid.kaid", "gid.kaname", "gid.kaid":
			ka = true
		}
	}
	p.RemapPossible = !ka && (clash > 0 || remap && !rm.empty())
}

// remapCount: the datasets a remap walks.
func remapCount(items []MoveItem, rm *MoveRemap) int {
	if rm.empty() {
		return 0
	}
	n := 0
	for _, it := range items {
		if it.Type == "filesystem" {
			n++
		}
	}
	return n
}

// ---- the walk ----

// What the walk does to one entry; tests replace them (they cannot chown, nor own files of
// other users).
var (
	remapStat   = remapStatOS
	remapLchown = func(r *os.Root, rel string, uid, gid int) error { return r.Lchown(rel, uid, gid) }
	// remapObjects: about how many entries the file system at dir holds (statfs: on ZFS
	// f_files - f_ffree is the dataset's objects); 0 = not known
	remapObjects = func(dir string) int64 {
		var st syscall.Statfs_t
		if syscall.Statfs(dir, &st) != nil {
			return 0
		}
		return max(0, int64(st.Files)-int64(st.Ffree))
	}
)

// remapStatOS: an entry's owner, group, inode and links, from its Lstat.
func remapStatOS(e sys.TreeEntry) (uid, gid int, ino, nlink uint64) {
	st, ok := e.Info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, -1, 0, 0
	}
	return int(st.Uid), int(st.Gid), uint64(st.Ino), uint64(st.Nlink)
}

// remapBatch: the walk hands getfacl this many paths (or remapBatchBytes of them) at a time.
var (
	remapBatch      = 1000
	remapBatchBytes = 128 << 10
)

// remapACL: an ACL (getfacl -n's entry lines) with the mapped numbers; false = nothing in it
// is mapped.
func remapACL(lines []string, users, groups map[int]int) ([]string, bool) {
	out := make([]string, 0, len(lines))
	changed := false
	for _, l := range lines {
		a, ok := parseACE(l)
		if !ok {
			out = append(out, strings.TrimSpace(l))
			continue
		}
		for _, k := range []struct {
			pre string
			m   map[int]int
		}{{"user:", users}, {"group:", groups}} {
			if id, ok := strings.CutPrefix(a.who, k.pre); ok {
				if n, err := strconv.Atoi(id); err == nil {
					if to, ok := k.m[n]; ok {
						a.who = k.pre + strconv.Itoa(to)
						changed = true
					}
				}
			}
		}
		out = append(out, a.String())
	}
	return out, changed
}

type remapResult struct {
	files, owners, acls int64
}

// remapTree walks the file system mounted at root with docs/06's rules (lchown, never
// following a link, not into a child dataset, not into .zfs or .keelnas) and maps owners and
// ACL entries. Every entry is changed from what it had before, once: an inode with more
// than one link is done at its first name only. ACLs: getfacl -n for a batch of entries,
// setfacl only for those whose ACL names a mapped number, one setfacl for every group of
// entries that get the same ACL (the existing entries are replaced in one step, setACL).
// files gets the count so far. The error lists what could not be changed.
func (s *Server) remapTree(ctx context.Context, root string, users, groups map[int]int, files func(int64)) (remapResult, error) {
	var res remapResult
	var errs []string
	note := func(e string) {
		if len(errs) < 20 {
			errs = append(errs, e)
		}
	}
	failed := int64(0)
	seen := map[uint64]bool{}
	var batch []string
	size := 0
	flush := func() {
		if len(batch) == 0 {
			return
		}
		type group struct {
			had   int
			acl   []string
			paths []string
		}
		byACL := map[string]*group{}
		var order []string
		for i, lines := range s.readACLs(batch, len(batch), "-n") {
			want, ok := remapACL(lines, users, groups)
			if !ok {
				continue
			}
			k := strconv.Itoa(len(lines)) + "|" + strings.Join(want, ",")
			g := byACL[k]
			if g == nil {
				g = &group{had: len(lines), acl: want}
				byACL[k] = g
				order = append(order, k)
			}
			g.paths = append(g.paths, batch[i])
		}
		for _, k := range order {
			g := byACL[k]
			if err := s.setACL(g.paths, g.had, g.acl); err != nil {
				failed += int64(len(g.paths))
				note(err.Error())
				continue
			}
			res.acls += int64(len(g.paths))
		}
		batch, size = batch[:0], 0
	}
	werrs, err := sys.WalkTree(root, chownSkip, func(r *os.Root, e sys.TreeEntry) error {
		if ctx.Err() != nil {
			return sys.ErrStop
		}
		uid, gid, ino, nlink := remapStat(e)
		if nlink > 1 && !e.Info.IsDir() {
			if seen[ino] {
				return nil // another name of an inode done already
			}
			seen[ino] = true
		}
		res.files++
		files(res.files)
		nu, uok := users[uid]
		ng, gok := groups[gid]
		if uok || gok {
			if !uok {
				nu = uid
			}
			if !gok {
				ng = gid
			}
			if err := remapLchown(r, e.Rel, nu, ng); err != nil {
				failed++
				return err
			}
			res.owners++
		}
		if e.Info.IsDir() || e.Info.Mode().IsRegular() { // links and devices: no ACL of their own here
			p := filepath.Join(root, e.Rel)
			batch = append(batch, p)
			size += len(p) + 1
			if len(batch) >= remapBatch || size >= remapBatchBytes {
				flush()
			}
		}
		return nil
	})
	if err == nil {
		flush()
	}
	for _, e := range werrs {
		note(e.Error())
	}
	if err != nil {
		return res, err
	}
	if len(errs) > 0 {
		return res, mvErrf("remap.entries", root, max(failed, int64(len(werrs))), strings.Join(errs, "; "))
	}
	return res, nil
}

// ---- the phase ----

// mvRemapRun is "finish" with a map (the task is running, phase remapping): the datasets
// read-write and mounted (still no shares), every file system walked, then the normal finish.
func (s *Server) mvRemapRun(ctx context.Context, t *MoveTask, prog *mvProg) {
	if err := s.mvFinishPrep(t); err != nil {
		s.mvFailed(t, err)
		return
	}
	users, groups := t.Remap.maps()
	for i := range t.Items {
		if t.Items[i].Type != "filesystem" {
			continue
		}
		if err := s.mvRemapItem(ctx, t, i, users, groups, prog); err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			s.mvFailed(t, err)
			return
		}
	}
	prog.idle()
	if _, err := s.mvFinishTail(ctx, t); err != nil {
		s.mvFailed(t, err)
	}
}

// mvRemapItem walks one received file system: the snapshot first (or, when a walk was cut
// off, back to it), the walk, "done" in the task file, then the snapshot goes.
func (s *Server) mvRemapItem(ctx context.Context, t *MoveTask, i int, users, groups map[int]int, prog *mvProg) error {
	it := &t.Items[i]
	if it.Remap == nil {
		it.Remap = &mvItemRemap{}
	}
	snap := remapSnap(t.ID)
	has := s.snapsOf(it.Target)[snap]
	if it.Remap.State == "done" {
		if has { // cut off between "done" and the destroy
			s.run("", "zfs", "destroy", it.Target+"@"+snap)
		}
		return nil
	}
	switch {
	case has:
		// a walk that was cut off (or had not begun): back to before it, walk again
		if _, err := s.run("", "zfs", "rollback", "-r", it.Target+"@"+snap); err != nil {
			return fmt.Errorf("roll %s back to %s: %v", it.Target, snap, err)
		}
		if it.Remap.State == "walking" {
			it.Remap.Redone++
			s.Log.Printf("move %s: %s: the remap was cut off: rolled back to %s, walking again", t.ID, it.Target, snap)
		}
	case it.Remap.State == "walking":
		return mvErrf("remap.nosnap", it.Target, snap)
	default:
		if _, err := s.run("", "zfs", "snapshot", it.Target+"@"+snap); err != nil {
			return fmt.Errorf("snapshot %s@%s: %v", it.Target, snap, err)
		}
	}
	out, err := s.Sys.Run("", "zfs", "get", "-H", "-o", "value", "mountpoint", it.Target)
	mp := strings.TrimSpace(out)
	if err != nil || !strings.HasPrefix(mp, "/") {
		return fmt.Errorf("%s is not mounted (%s)", it.Target, mp)
	}
	it.Remap.State, it.Remap.Files, it.Remap.Owners, it.Remap.ACLs = "walking", 0, 0, 0
	it.Remap.Total = remapObjects(mp)
	s.mvPut(t)
	res, err := s.remapTree(ctx, mp, users, groups, func(n int64) { prog.remapAt(i, n) })
	it.Remap.Files, it.Remap.Owners, it.Remap.ACLs = res.files, res.owners, res.acls
	if err != nil {
		return err
	}
	// done first, then the snapshot goes: a restart in between finds it done
	it.Remap.State = "done"
	it.Remap.Total = max(it.Remap.Total, res.files)
	s.mvPut(t)
	if _, err := s.run("", "zfs", "destroy", it.Target+"@"+snap); err != nil {
		t.Notes = append(t.Notes, mvMsg("note.snapstays", it.Target, snap, err))
	}
	s.Log.Printf("move %s: %s remapped: %d entries, %d owners, %d ACLs", t.ID, it.Target, res.files, res.owners, res.acls)
	return nil
}
