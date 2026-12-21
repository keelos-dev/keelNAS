package nas

// What one account (or group) can actually reach in a share, folder by folder (docs/16).
//
// The answer is the system's own: a process of its own (keelnasd _access) takes the account's
// uid and groups, the way smbd does for a connection, and asks the kernel with access(2) for
// every folder of the level shown. So entries set on deeper folders, ones changed in Windows'
// security tab, deny entries and folders above it cannot pass are all counted the way ZFS counts
// them. The ACLs (read as root, as the folders page does) only say why: which entry gave or took
// it, and from which folder it was inherited. Samba's own layer is added on top: who is not in
// a share's "valid users" gets nothing in it, a disabled account nothing anywhere.
//
// Only folders are listed, never files or their number (the user, docs/16 section 2.2).

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"keelnas/internal/sys"
)

// The five answers (docs/16 section 2.2).
const (
	AccessRW   = "rw"   // read, and make and change things in it
	AccessRO   = "ro"   // enter and read, change nothing
	AccessPass = "pass" // enter and see the folders below, the files here not readable
	AccessNone = "none" // no way in; Windows does not even show the name (hide unreadable)
	AccessDeny = "deny" // an explicit deny entry keeps him out
)

// accessNobody is the uid a group is asked with ("what do its members get at least"): nobody's,
// which owns nothing in a share, so owner@ entries never count.
const accessNobody = 65534

// accessMixedBudget: how many folders below the shown ones are read to mark those under which
// something is set of its own (Mixed); past it a folder with folders in it is marked anyway.
var accessMixedBudget = 5000

// accessProbe asks the kernel, as uid/gid/groups, what each path allows: per path "" (not
// reachable: a folder above cannot be passed, or it is gone) or "e" followed by the granted
// letters of r, w, x. Tests replace it.
var accessProbe = func(uid, gid int, groups []int, paths []string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return accessProbeExec(exe, uid, gid, groups, paths)
}

// AccessChild is "keelnasd _access", started with the account's credentials: NUL-separated
// paths from in, one line per path to out (see accessProbe).
func AccessChild(in io.Reader, out io.Writer) error {
	b, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(out)
	for _, p := range strings.Split(string(b), "\x00") {
		if p == "" {
			continue
		}
		var m strings.Builder
		if syscall.Access(p, 0) == nil {
			m.WriteByte('e')
			for _, c := range []struct {
				bit  uint32
				name byte
			}{{4, 'r'}, {2, 'w'}, {1, 'x'}} {
				if syscall.Access(p, c.bit) == nil {
					m.WriteByte(c.name)
				}
			}
		}
		w.WriteString(m.String() + "\n")
	}
	return w.Flush()
}

// AccessWhy says why an answer is what it is.
type AccessWhy struct {
	// Code: entry (Who's entry decided it), no_entry (no entry gives it), not_in_share (not in
	// the share's list: Samba lets him not in), disabled (the account is disabled), blocked (a
	// folder above, At, cannot be passed), unknown (the system says no but no entry says so:
	// something outside the ACL, such as the file system's own state)
	Code string `json:"code"`
	// Who: the entry's name as a share writes it (alice, @sales) or everyone@, owner@, group@
	Who  string `json:"who,omitempty"`
	Deny bool   `json:"deny,omitempty"`
	// Inherited: the entry came from a folder above; From is that folder ("" = the share's
	// root), nil when it was not found any more (moved in from elsewhere)
	Inherited bool    `json:"inherited,omitempty"`
	From      *string `json:"from,omitempty"`
	At        string  `json:"at,omitempty"` // blocked: the folder he cannot pass ("" = the share's root)
}

// AccessEntry is one folder: what the account gets there and why.
type AccessEntry struct {
	Name   string    `json:"name"`
	Access string    `json:"access"`
	Why    AccessWhy `json:"why"`
	// Mixed: below it something is set of its own (an entry not inherited, a deny), so what he
	// gets further down may differ; marked when unsure (docs/16 section 2.2)
	Mixed bool `json:"mixed,omitempty"`
}

// AccessView is the answer of POST /v1/shares/{name}/access.
type AccessView struct {
	Who      string        `json:"who"`
	Kind     string        `json:"kind"` // user | group
	Via      []string      `json:"via"`  // a user's groups (keelAuth's nesting is unfolded by the sync)
	Disabled bool          `json:"disabled"`
	Share    string        `json:"share"`
	Path     string        `json:"path"` // "" = the share's root
	Self     AccessEntry   `json:"self"`
	Children []AccessEntry `json:"children"`
}

// accessWho is an account as the kernel sees it.
type accessWho struct {
	name     string // alice, @sales
	group    bool
	uid      int
	gids     []int
	groups   []string // the names of gids
	disabled bool
	members  []*accessWho // a group's enabled members
}

func (s *Server) accessWhoOf(st *State, who string) (*accessWho, error) {
	pg, err := s.pwGroups()
	if err != nil {
		return nil, err
	}
	pu, err := s.pwUsers()
	if err != nil {
		return nil, err
	}
	return accessWhoIn(st, who, pu, pg)
}

// accessWhoIn is accessWhoOf on the system's users (pu) and groups (pg) read once. A group's
// members are filled in (members), for inShare.
func accessWhoIn(st *State, who string, pu map[string]PwUser, pg map[string]PwGroup) (*accessWho, error) {
	who = strings.TrimSpace(who)
	if who == "" || aclWho(st, who) == "" {
		return nil, notFound("no user or group %q on this keelNAS", who)
	}
	if g, ok := strings.CutPrefix(who, "@"); ok {
		grp, ok := pg[g]
		if !ok {
			return nil, notFound("group %s has no system group (apply first)", g)
		}
		w := &accessWho{name: who, group: true, uid: accessNobody, gids: []int{grp.GID}, groups: []string{g}}
		for _, m := range grp.Members {
			if mw, err := accessWhoIn(st, m, pu, pg); err == nil && !mw.disabled {
				w.members = append(w.members, mw)
			}
		}
		return w, nil
	}
	u, ok := pu[who]
	if !ok {
		return nil, notFound("user %s has no system account (apply first)", who)
	}
	w := &accessWho{name: who, uid: u.UID}
	add := func(name string, gid int) {
		if !slices.Contains(w.gids, gid) {
			w.gids = append(w.gids, gid)
			w.groups = append(w.groups, name)
		}
	}
	names := make([]string, 0, len(pg))
	for n := range pg {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names { // the primary group first: the kernel's gid
		if pg[n].GID == u.GID {
			add(n, u.GID)
		}
	}
	if len(w.gids) == 0 {
		w.gids, w.groups = []int{u.GID}, []string{strconv.Itoa(u.GID)}
	}
	for _, n := range names {
		if slices.Contains(pg[n].Members, who) {
			add(n, pg[n].GID)
		}
	}
	if st.Directory != nil {
		for _, du := range st.Directory.Users {
			if du.Name == who && du.Problem == "" && !du.Enabled {
				w.disabled = true
			}
		}
	}
	return w, nil
}

// via: the groups worth naming (keelNAS's own group, which every account is in, is not).
func (w *accessWho) via() []string {
	out := []string{}
	if w.group {
		return out
	}
	for _, g := range w.groups {
		if g != Group {
			out = append(out, g)
		}
	}
	slices.Sort(out)
	return out
}

// inShare: Samba's "valid users" of the share (config.go) lets him in. A group is in when it is
// named there, or when every one of its enabled members is let in (what the members get at
// least: a group set only on folders further down, its people in through another group).
func (w *accessWho) inShare(valid []string) bool {
	if slices.Contains(valid, w.name) {
		return true
	}
	for _, g := range w.groups {
		if slices.Contains(valid, "@"+g) {
			return true
		}
	}
	if w.group && len(w.members) > 0 {
		for _, m := range w.members {
			if !m.inShare(valid) {
				return false
			}
		}
		return true
	}
	return false
}

// AccessWhoList is the answer of GET /v1/access/who.
type AccessWhoList struct {
	// In: the users and groups (@name) that get into at least one share, disabled accounts
	// left out (docs/16 section 7.1); the page lists these unless asked for all
	In []string `json:"in"`
}

// getAccessWho is GET /v1/access/who: who gets into any share at all, by the same rule as
// POST /v1/shares/{name}/access (the share's list, its managers, the names on its folders).
func (s *Server) getAccessWho(r *http.Request) (any, error) {
	st := s.State()
	pg, err := s.pwGroups()
	if err != nil {
		return nil, err
	}
	pu, err := s.pwUsers()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	valids := make([][]string, 0, len(st.Shares))
	for _, sh := range st.Shares {
		valids = append(valids, union(union(sh.RW, sh.RO), union(sh.Managers, s.guests[sh.Name])))
	}
	s.mu.Unlock()
	var names []string
	for _, u := range st.Users {
		names = append(names, u.Name)
	}
	if st.Directory != nil {
		for _, u := range st.Directory.Users {
			names = append(names, u.Name)
		}
		for _, g := range st.Directory.Groups {
			names = append(names, "@"+g.Name)
		}
	}
	out := AccessWhoList{In: []string{}}
	for _, n := range names {
		w, err := accessWhoIn(st, n, pu, pg)
		if err != nil || w.disabled || slices.Contains(out.In, n) {
			continue
		}
		for _, v := range valids {
			if w.inShare(v) {
				out.In = append(out.In, n)
				break
			}
		}
	}
	slices.Sort(out.In)
	return out, nil
}

// facl is a path's ACL with its owner and group, as getfacl prints them.
type facl struct {
	owner, group string
	acl          []ace
}

// readFacls reads the ACLs of paths with their owner and group, 200 paths per getfacl.
func (s *Server) readFacls(paths []string) []facl {
	parse := func(out string) []facl {
		var res []facl
		for _, l := range strings.Split(out, "\n") {
			l = strings.TrimSpace(l)
			switch {
			case strings.HasPrefix(l, "# file:"):
				res = append(res, facl{})
			case len(res) == 0 || l == "":
			case strings.HasPrefix(l, "# owner:"):
				res[len(res)-1].owner = strings.TrimSpace(strings.TrimPrefix(l, "# owner:"))
			case strings.HasPrefix(l, "# group:"):
				res[len(res)-1].group = strings.TrimSpace(strings.TrimPrefix(l, "# group:"))
			case strings.HasPrefix(l, "#"):
			default:
				if a, ok := parseACE(l); ok {
					res[len(res)-1].acl = append(res[len(res)-1].acl, a)
				}
			}
		}
		return res
	}
	res := make([]facl, 0, len(paths))
	for len(paths) > 0 {
		n := min(len(paths), 200)
		chunk := paths[:n]
		paths = paths[n:]
		out, _ := s.Sys.Run("", "getfacl", chunk...)
		got := parse(out)
		if len(got) != len(chunk) { // one went away meanwhile, or a name with a line break
			got = got[:0]
			for _, p := range chunk {
				out, _ := s.Sys.Run("", "getfacl", p)
				one := parse(out)
				if len(one) != 1 {
					one = []facl{{}}
				}
				got = append(got, one[0])
			}
		}
		res = append(res, got...)
	}
	return res
}

// matches: the entry is for this account. files: the entry is one a file below hands down,
// whose owner is somebody else, so owner@ does not count.
func (w *accessWho) matches(a ace, f facl, files bool) bool {
	id, isNum := func(s string) (int, bool) { n, err := strconv.Atoi(s); return n, err == nil }(a.who[strings.IndexByte(a.who, ':')+1:])
	switch {
	case a.who == "everyone@":
		return true
	case a.who == "owner@":
		return !files && !w.group && (f.owner == w.name || f.owner == strconv.Itoa(w.uid))
	case a.who == "group@":
		return slices.Contains(w.groups, f.group) || slices.Contains(w.gids, func() int { n, _ := strconv.Atoi(f.group); return n }())
	case strings.HasPrefix(a.who, "user:"):
		n := strings.TrimPrefix(a.who, "user:")
		return !w.group && (n == w.name || isNum && id == w.uid)
	case strings.HasPrefix(a.who, "group:"):
		n := strings.TrimPrefix(a.who, "group:")
		return slices.Contains(w.groups, n) || isNum && slices.Contains(w.gids, id)
	}
	return false
}

// decide is NFSv4's order rule for one permission letter: the first entry for him that has it
// decides, allow or deny. -1: no entry has it (denied).
func (w *accessWho) decide(acl []ace, f facl, bit byte, files bool) int {
	for i, a := range acl {
		if strings.Contains(a.flags, "i") || !strings.Contains(a.perm, string(bit)) || !w.matches(a, f, files) {
			continue
		}
		return i
	}
	return -1
}

// origin: the folder (index into chain, from the nearest up) where an inherited entry was set.
func origin(a ace, chain []facl) int {
	for i := len(chain) - 1; i >= 0; i-- {
		for _, b := range chain[i].acl {
			if b.who == a.who && b.kind == a.kind && !b.inherited() && strings.ContainsAny(b.flags, "fd") {
				return i
			}
		}
	}
	return -1
}

// classify: what a folder gives him, from the kernel's letters (mask) and its ACL (f); chain
// are the folders above it (their ACLs) and rels their paths, for where an entry came from.
func (w *accessWho) classify(mask string, f facl, chain []facl, rels []string) (string, AccessWhy) {
	why := func(i int) AccessWhy {
		if i < 0 {
			return AccessWhy{Code: "no_entry"}
		}
		a := f.acl[i]
		y := AccessWhy{Code: "entry", Who: shareName(a.who), Deny: a.kind == "deny"}
		if a.inherited() {
			y.Inherited = true
			if j := origin(a, chain); j >= 0 {
				from := rels[j]
				y.From = &from
			}
		}
		return y
	}
	has := func(c byte) bool { return strings.IndexByte(mask, c) >= 0 }
	if !has('x') || !has('r') {
		bit := byte('x')
		if has('x') {
			bit = 'r'
		}
		i := w.decide(f.acl, f, bit, false)
		switch {
		case i >= 0 && f.acl[i].kind == "deny":
			return AccessDeny, why(i)
		case i >= 0: // an entry allows it, the system says no
			return AccessNone, AccessWhy{Code: "unknown"}
		}
		return AccessNone, why(-1)
	}
	if has('w') {
		return AccessRW, why(w.decide(f.acl, f, 'w', false))
	}
	r := w.decide(f.acl, f, 'r', false)
	down := handedDown(f.acl, false)
	if i := w.decide(down, f, 'r', true); i >= 0 && down[i].kind == "allow" {
		return AccessRO, why(r)
	}
	return AccessPass, why(r)
}

// ownBelow: something is set of its own on this folder: a named entry or a deny that is not
// inherited, or its entries were all taken away (ownACL).
func ownBelow(acl []ace) bool {
	for _, a := range acl {
		if !a.inherited() && (a.named() || a.kind == "deny") {
			return true
		}
	}
	return ownACL(acl)
}

// mixedBelow: is anything set of its own in the folders below dir (dir itself not counted)?
// Reads at most *budget folders until end; when either runs out (*budget is then 0), true if
// dir has folders in it at all.
func (s *Server) mixedBelow(dir string, budget *int, end time.Time) bool {
	queue := subdirPaths(dir)
	for len(queue) > 0 {
		if time.Now().After(end) {
			*budget = 0
		}
		if *budget <= 0 {
			return true
		}
		n := min(len(queue), 200, *budget)
		batch := queue[:n]
		queue = queue[n:]
		*budget -= n
		for i, f := range s.readFacls(batch) {
			if ownBelow(f.acl) {
				return true
			}
			queue = append(queue, subdirPaths(batch[i])...)
		}
	}
	return false
}

func subdirPaths(dir string) []string {
	names := folderDirs(dir)
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = filepath.Join(dir, n)
	}
	return out
}

type accessReq struct {
	Who  string `json:"who"`
	Path string `json:"path"` // in the share, "/" separated; "" = its root
	// NoMixed: leave out "different below" (POST .../access/mixed gives it, it can take long)
	NoMixed bool `json:"no_mixed"`
}

// postShareAccess is POST /v1/shares/{name}/access {who, path}: what who gets in the folder
// path and in each folder directly in it. A POST, not a GET: keel lets its read-only logins
// read every GET of keelNAS, and this is for the keelNAS managers only (docs/16 section 2.4).
// It changes nothing.
func (s *Server) postShareAccess(r *http.Request) (any, error) {
	var req accessReq
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	rel, err := sys.CleanRel(req.Path)
	if err != nil {
		return nil, bad("bad path %q", req.Path)
	}
	if rel == "." {
		rel = ""
	}
	st := s.State()
	sh, root, err := s.shareRootOf(st, r.PathValue("name"))
	if err != nil {
		return nil, err
	}
	w, err := s.accessWhoOf(st, req.Who)
	if err != nil {
		return nil, err
	}
	chain, rels, err := accessChain(sh.Name, root, rel)
	if err != nil {
		return nil, err
	}
	here := chain[len(chain)-1]
	names := folderDirs(here)
	s.mu.Lock()
	valid := union(union(sh.RW, sh.RO), union(sh.Managers, s.guests[sh.Name]))
	s.mu.Unlock()

	view := &AccessView{Who: w.name, Kind: "user", Via: w.via(), Disabled: w.disabled, Share: sh.Name, Path: rel,
		Self: AccessEntry{Name: filepath.Base(here)}, Children: []AccessEntry{}}
	if w.group {
		view.Kind = "group"
	}
	if rel == "" {
		view.Self.Name = ""
	}
	s.accessNote(*sh, r, w.name, rel)
	outside := ""
	switch {
	case w.disabled:
		outside = "disabled"
	case !w.inShare(valid):
		outside = "not_in_share"
	}
	if outside != "" {
		view.Self.Access, view.Self.Why = AccessNone, AccessWhy{Code: outside}
		for _, n := range names {
			view.Children = append(view.Children, AccessEntry{Name: n, Access: AccessNone, Why: AccessWhy{Code: outside}})
		}
		return view, nil
	}

	kids := make([]string, len(names))
	for i, n := range names {
		kids[i] = filepath.Join(here, n)
	}
	masks, err := accessProbe(w.uid, w.gids[0], w.gids, append(slices.Clone(chain), kids...))
	if err != nil {
		return nil, err
	}
	if len(masks) != len(chain)+len(kids) {
		return nil, fmt.Errorf("access check: %d answers for %d folders", len(masks), len(chain)+len(kids))
	}
	acls := s.readFacls(append(slices.Clone(chain), kids...))
	// the first folder of the chain he cannot pass (no x), -1 none
	blocked := -1
	for i := range chain {
		if !strings.Contains(masks[i], "x") {
			blocked = i
			break
		}
	}
	last := len(chain) - 1
	if blocked >= 0 && blocked < last {
		view.Self.Access = AccessNone
		if a, y := w.classify(masks[blocked], acls[blocked], acls[:blocked], rels[:blocked]); a == AccessDeny {
			y.Code, y.At = "blocked", rels[blocked]
			view.Self.Why = y
		} else {
			view.Self.Why = AccessWhy{Code: "blocked", At: rels[blocked]}
		}
	} else {
		view.Self.Access, view.Self.Why = w.classify(masks[last], acls[last], acls[:last], rels[:last])
	}
	var mixed []bool
	if !req.NoMixed {
		mixed = s.mixedOf(kids)
	}
	for i, n := range names {
		e := AccessEntry{Name: n}
		if blocked >= 0 {
			e.Access, e.Why = AccessNone, AccessWhy{Code: "blocked", At: rels[blocked]}
		} else {
			e.Access, e.Why = w.classify(masks[len(chain)+i], acls[len(chain)+i], acls[:len(chain)], rels)
		}
		if mixed != nil {
			e.Mixed = mixed[i]
		}
		view.Children = append(view.Children, e)
	}
	return view, nil
}

// accessChain: the folders from the share's root down to rel, none of them a link, and their
// paths in the share.
func accessChain(share, root, rel string) ([]string, []string, error) {
	chain := []string{root}
	rels := []string{""}
	if rel != "" {
		for _, el := range strings.Split(rel, "/") {
			p := filepath.Join(chain[len(chain)-1], el)
			fi, err := os.Lstat(p)
			if err != nil || !fi.IsDir() || slices.Contains(chownSkip, el) {
				return nil, nil, notFound("no folder %s in share %s", rel, share)
			}
			chain = append(chain, p)
			rels = append(rels, strings.TrimPrefix(rels[len(rels)-1]+"/"+el, "/"))
		}
	}
	return chain, rels, nil
}

// accessMixedTTL: how long a folder's "different below" is kept. Finding it reads the folders
// below, which on a share of many small files on disks takes long the first time (docs/16
// section 7.5); it does not depend on who is looked at.
const accessMixedTTL = 5 * time.Minute

// accessMixedWait: past this, the folders not yet looked at are marked as when the budget runs
// out (true when they have folders in them), and not kept.
var accessMixedWait = 20 * time.Second

// mixedOf is mixedBelow for each of dirs, from what was found in the last accessMixedTTL, with
// one budget (folders and time) for them all.
func (s *Server) mixedOf(dirs []string) []bool {
	out := make([]bool, len(dirs))
	now := s.now()
	budget := accessMixedBudget
	end := time.Now().Add(accessMixedWait)
	for i, d := range dirs {
		s.hmu.Lock()
		hit, ok := s.mixedSeen[d]
		s.hmu.Unlock()
		if ok && now.Sub(hit.at) < accessMixedTTL {
			out[i] = hit.mixed
			continue
		}
		if time.Now().After(end) {
			budget = 0
		}
		out[i] = s.mixedBelow(d, &budget, end)
		if budget > 0 { // a sure answer (neither budget ran out in it): keep it
			s.hmu.Lock()
			if s.mixedSeen == nil {
				s.mixedSeen = map[string]mixedHit{}
			}
			for k, v := range s.mixedSeen {
				if now.Sub(v.at) >= accessMixedTTL {
					delete(s.mixedSeen, k)
				}
			}
			s.mixedSeen[d] = mixedHit{out[i], now}
			s.hmu.Unlock()
		}
	}
	return out
}

// mixedForget: a folder's permissions changed through keelNAS; what was found below is old.
func (s *Server) mixedForget(h func(*http.Request) (any, error)) func(*http.Request) (any, error) {
	return func(r *http.Request) (any, error) {
		v, err := h(r)
		s.hmu.Lock()
		s.mixedSeen = nil
		s.hmu.Unlock()
		return v, err
	}
}

type mixedHit struct {
	mixed bool
	at    time.Time
}

type mixedReq struct {
	Path string `json:"path"`
}

// postShareMixed is POST /v1/shares/{name}/access/mixed {path}: for each folder directly in
// path, whether something is set of its own further down ("different below"), the part of
// POST .../access that can take long; the page asks it after the level is shown, with
// no_mixed there. {"path", "mixed": {name: bool}}.
func (s *Server) postShareMixed(r *http.Request) (any, error) {
	var req mixedReq
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	rel, err := sys.CleanRel(req.Path)
	if err != nil {
		return nil, bad("bad path %q", req.Path)
	}
	if rel == "." {
		rel = ""
	}
	sh, root, err := s.shareRootOf(s.State(), r.PathValue("name"))
	if err != nil {
		return nil, err
	}
	chain, _, err := accessChain(sh.Name, root, rel)
	if err != nil {
		return nil, err
	}
	kids := subdirPaths(chain[len(chain)-1])
	m := s.mixedOf(kids)
	res := map[string]bool{}
	for i, k := range kids {
		res[filepath.Base(k)] = m[i]
	}
	return map[string]any{"path": rel, "mixed": res}, nil
}

// accessNote records in the share's access records (when they are on) that a keelNAS manager
// looked at what somebody can reach (docs/16 section 2.4), the way auditNote records a change of
// permissions; one record per manager, account and share in 10 minutes, not one per folder
// opened.
func (s *Server) accessNote(sh Share, r *http.Request, who, path string) {
	if !sh.Audit {
		return
	}
	by := r.Header.Get("X-Keel-User")
	if by == "" {
		by = "keel"
	}
	key := by + "\x00" + strings.ToLower(sh.Name) + "\x00" + who
	now := s.now()
	s.hmu.Lock()
	if s.accessSeen == nil {
		s.accessSeen = map[string]time.Time{}
	}
	if t, ok := s.accessSeen[key]; ok && now.Sub(t) < 10*time.Minute {
		s.hmu.Unlock()
		return
	}
	for k, t := range s.accessSeen {
		if now.Sub(t) >= 10*time.Minute {
			delete(s.accessSeen, k)
		}
	}
	s.accessSeen[key] = now
	s.hmu.Unlock()
	rec := AuditRecord{Time: now.UTC().Format(time.RFC3339), User: by, Share: sh.Name, Act: "access", Path: path, Detail: "looked at what " + who + " can reach (keelNAS)"}
	if err := s.auditAppend(sh, []AuditRecord{rec}); err != nil {
		s.Log.Printf("audit: %v", err)
	}
}

// accessProbeExec runs exe _access as uid with gid and groups (the child's whole set).
func accessProbeExec(exe string, uid, gid int, groups []int, paths []string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := accessCmd(ctx, exe, uid, gid, groups)
	c.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	out, err := c.Output()
	if err != nil {
		return nil, fmt.Errorf("access check as uid %d: %v", uid, err)
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(paths) == 0 {
		lines = nil
	}
	return lines, nil
}
