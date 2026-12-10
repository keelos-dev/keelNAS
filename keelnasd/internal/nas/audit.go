package nas

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Access records (docs/04 section 18): for a share with "audit" on, Samba's vfs_full_audit
// writes every open, rename, delete and new folder to syslog (facility LOCAL5, priority INFO);
// syslogd puts them in auditLog; once a minute keelnasd takes that file, keeps what says who
// did what to which file (the opens that only look at a file's attributes, Explorer's
// desktop.ini and thumbnails and the same thing again within a minute are dropped) and appends
// it to <pool>/.keelnas/audit/<share>/<UTC date>.jsonl on the share's own pool: the records
// outlive a system disk swap, and no share shows them. Kept auditKeepDefault days, or as long
// as the setting says (docs/15).

const (
	auditSyslogConf  = "/usr/local/etc/syslog.d/keelnas-audit.conf"
	auditKeepDefault = 365   // days, when nothing is set
	auditKeepMax     = 36500 // the longest that can be set, other than "never deleted"
	auditMaxDays     = 366   // one query looks at most this many days
	auditMaxRecords  = 5000  // and answers at most this many records
)

// auditLog is where syslogd writes the lines (a variable for the tests).
var auditLog = "/var/log/keelnas-audit.log"

// auditSyslogText: local5.info only, into auditLog. "*.notice" (/var/log/messages) does not
// take INFO, so the lines go nowhere else.
const auditSyslogText = "# Written by keelnasd: Samba's access records (vfs_full_audit), docs/04 section 18.\nlocal5.info\t" + "%s\n"

// auditSmb is what a share with audit on adds to its section of smb4.conf. full_audit comes
// first so that it sees every call. create_file carries the access mask (docs/04 18.1):
// reading the data and only looking at the attributes are told apart there.
const auditSmb = `  full_audit:prefix = %u|%I|%S
  full_audit:success = connect create_file renameat unlinkat mkdirat fset_nt_acl
  full_audit:failure = connect create_file renameat unlinkat mkdirat fset_nt_acl
  full_audit:facility = LOCAL5
  full_audit:priority = INFO
`

// AuditRecord is one access as it is kept and shown.
type AuditRecord struct {
	Time  string `json:"time"` // RFC 3339, UTC
	User  string `json:"user"`
	IP    string `json:"ip"`
	Share string `json:"share"`
	// Act: connect, read, write, create, rename, delete, mkdir, acl (the permissions of Path
	// were changed; Detail is the list after it), or denied (a refused open, rename, delete,
	// new folder or change of permissions; Detail says which and why)
	Act    string `json:"act"`
	Path   string `json:"path,omitempty"` // in the share, "/" separated, no leading slash
	To     string `json:"to,omitempty"`   // rename: the new path
	Detail string `json:"detail,omitempty"`
	// below (auditShape): a change of permissions under a path whose permissions the same
	// user changed a moment ago; auditStore decides with the ACL whether it is a record
	below bool
}

// The access mask bits that say the data is read or written (MS-SMB2 2.2.13.1).
const (
	maskReadData   = 0x00000001
	maskWriteData  = 0x00000002
	maskAppendData = 0x00000004
	maskWriteDAC   = 0x00040000
	maskWriteOwner = 0x00080000
	maskMaxAllowed = 0x02000000
	maskGenericAll = 0x10000000
	maskGenWrite   = 0x40000000
	maskGenRead    = 0x80000000
)

// parseSyslogTime reads the start of a syslogd line: RFC 3164 ("Nov 18 09:31:08 ", no year:
// the latest such time that is not after now) or RFC 3339. It returns the time and the rest.
func parseSyslogTime(line string, now time.Time) (time.Time, string, bool) {
	if len(line) > 20 && line[0] >= '0' && line[0] <= '9' {
		sp := strings.IndexByte(line, ' ')
		if sp > 0 {
			if t, err := time.Parse(time.RFC3339Nano, line[:sp]); err == nil {
				return t.UTC(), line[sp+1:], true
			}
		}
		return time.Time{}, "", false
	}
	if len(line) < 16 || line[15] != ' ' {
		return time.Time{}, "", false
	}
	loc := now.Location()
	t, err := time.ParseInLocation("Jan _2 15:04:05 2006", line[:15]+" "+strconv.Itoa(now.Year()), loc)
	if err != nil {
		return time.Time{}, "", false
	}
	if t.After(now.Add(24 * time.Hour)) { // December's lines read in January
		t = t.AddDate(-1, 0, 0)
	}
	return t.UTC(), line[16:], true
}

// auditNoise: names Windows opens by itself while a folder is shown.
func auditNoise(p string) bool {
	base := strings.ToLower(p[strings.LastIndexByte(p, '/')+1:])
	switch base {
	case "desktop.ini", "thumbs.db", ".ds_store", "autorun.inf", "folder.jpg", "folder.gif":
		return true
	}
	return strings.HasPrefix(base, "._") || strings.Contains(base, ":") // AppleDouble, a stream (Zone.Identifier)
}

// relPath turns what full_audit logs (an absolute path, or one relative to the share's root)
// into the path in the share.
func relPath(p, root string) string {
	if root != "" && (p == root || strings.HasPrefix(p, root+"/")) {
		p = p[len(root):]
	}
	p = strings.Trim(p, "/")
	if p == "." {
		return ""
	}
	return strings.TrimPrefix(p, "./")
}

// denied: a failure that is a refusal (not "no such file", which Explorer causes all the time).
func denied(status string) bool {
	s := strings.ToLower(status)
	return strings.Contains(s, "permission denied") || strings.Contains(s, "access denied") ||
		strings.Contains(s, "operation not permitted") || strings.Contains(s, "access_denied")
}

// What a line is besides its record (parseAuditLineKind), for auditShape.
const (
	lineRecord = iota
	lineDir    // a folder was opened as a folder: no record, but its path is a folder's
	lineOpen   // an open that did not say "folder": Explorer opens folders like that too
)

// tmpName: Samba makes a folder under a temporary name, ".::TMPNAME:D:<pid>%<number>:<name>",
// and renames it (seen with 4.22: the new folder gets its inherited ACL before anybody sees
// it). It returns the path with the real name; ok says it was such a name.
func tmpName(p string) (string, bool) {
	i := strings.LastIndexByte(p, '/') + 1
	rest, ok := strings.CutPrefix(p[i:], ".::TMPNAME:")
	if !ok {
		return p, false
	}
	// D:<pid>%<number>:<name>
	f := strings.SplitN(rest, ":", 3)
	if len(f) != 3 || f[2] == "" {
		return p, false
	}
	return p[:i] + f[2], true
}

// parseAuditLine turns one syslogd line into a record; ok=false for lines that are not
// full_audit's or that say nothing worth keeping. roots: share name -> its path.
func parseAuditLine(line string, now time.Time, roots map[string]string) (AuditRecord, bool) {
	r, kind, ok := parseAuditLineKind(line, now, roots)
	return r, ok && kind != lineDir
}

func parseAuditLineKind(line string, now time.Time, roots map[string]string) (AuditRecord, int, bool) {
	r, kind := AuditRecord{}, lineRecord
	set := func(k int) { kind = k }
	r, ok := parseAuditLine1(line, now, roots, set)
	return r, kind, ok
}

func parseAuditLine1(line string, now time.Time, roots map[string]string, kind func(int)) (AuditRecord, bool) {
	t, rest, ok := parseSyslogTime(line, now)
	if !ok {
		return AuditRecord{}, false
	}
	i := strings.Index(rest, "smbd_audit")
	if i < 0 {
		return AuditRecord{}, false
	}
	j := strings.Index(rest[i:], ": ")
	if j < 0 {
		return AuditRecord{}, false
	}
	msg := strings.TrimRight(rest[i+j+2:], "\r\n ")
	f := strings.Split(msg, "|")
	// user|ip|share|op|ok or fail (why)|args...
	if len(f) < 5 {
		return AuditRecord{}, false
	}
	r := AuditRecord{Time: t.Format(time.RFC3339), User: f[0], IP: f[1], Share: f[2]}
	op, status, args := f[3], f[4], f[5:]
	okCall := status == "ok"
	// An open to change the permissions that is refused (the client gets ACCESS_DENIED) does
	// not say so here: seen with Samba 4.22 on ZFS are "Operation not supported" and, on a
	// share's root, "Attribute not found". create_file looks at it: whatever it says but
	// "there is no such file".
	notThere := strings.Contains(strings.ToLower(status), "no such file")
	if !okCall && !denied(status) && !(op == "create_file" && !notThere) {
		return AuditRecord{}, false
	}
	root := roots[strings.ToLower(r.Share)] // keyed in lower case: a share's name is found in any case
	refuse := func(what, p string) (AuditRecord, bool) {
		r.Act, r.Path, r.Detail = "denied", relPath(p, root), what+": "+strings.TrimSuffix(strings.TrimPrefix(status, "fail ("), ")")
		return r, true
	}
	switch op {
	case "connect":
		if !okCall {
			r.Act, r.Detail = "denied", "connect: "+strings.TrimSuffix(strings.TrimPrefix(status, "fail ("), ")")
			return r, true
		}
		r.Act = "connect"
		return r, true
	case "create_file":
		// 0xMASK|file or dir|disposition|path
		if len(args) < 4 {
			return AuditRecord{}, false
		}
		mask, err := strconv.ParseUint(strings.TrimPrefix(args[0], "0x"), 16, 32)
		if err != nil {
			return AuditRecord{}, false
		}
		p := strings.Join(args[3:], "|")
		if auditNoise(p) {
			return AuditRecord{}, false
		}
		if !okCall {
			if mask&(maskWriteDAC|maskWriteOwner) != 0 {
				// somebody who may not tried to change the permissions or the owner: the
				// open for it is what fails, fset_nt_acl is never reached
				r.Act, r.Path, r.Detail = "denied", relPath(p, root), "permissions: not allowed"
				if r.Path == "" {
					// docs/15 section 8.3: nobody changes the root's list in Windows
					r.Detail = "permissions: the list of the share itself is set in keelNAS (the share's settings), not in Windows"
				}
				return r, true
			}
			if !denied(status) {
				return AuditRecord{}, false
			}
			return refuse("open", p)
		}
		if args[1] == "dir" {
			// entering a folder; a new one is mkdirat
			kind(lineDir)
			r.Path = relPath(p, root)
			return r, true
		}
		write := mask&(maskWriteData|maskAppendData|maskGenWrite|maskGenericAll) != 0
		read := mask&(maskReadData|maskGenRead|maskGenericAll|maskMaxAllowed) != 0
		switch disp := args[2]; {
		case disp == "create":
			r.Act = "create"
		case write || disp == "overwrite" || disp == "overwrite_if" || disp == "supersede":
			r.Act = "write"
		case read:
			r.Act = "read"
		default:
			return AuditRecord{}, false // attributes, security, a delete-on-close open (unlinkat follows)
		}
		r.Path = relPath(p, root)
		if r.Act != "create" {
			kind(lineOpen)
		}
		return r, true
	case "renameat":
		if len(args) < 2 {
			return AuditRecord{}, false
		}
		if _, tmp := tmpName(args[0]); tmp {
			return AuditRecord{}, false // the second half of a new folder: mkdirat has it
		}
		if !okCall {
			return refuse("rename", args[0])
		}
		r.Act, r.Path, r.To = "rename", relPath(args[0], root), relPath(args[1], root)
		return r, true
	case "unlinkat":
		if len(args) < 1 {
			return AuditRecord{}, false
		}
		if !okCall {
			return refuse("delete", args[0])
		}
		r.Act, r.Path = "delete", relPath(args[0], root)
		return r, !auditNoise(r.Path)
	case "mkdirat":
		if len(args) < 1 {
			return AuditRecord{}, false
		}
		p, _ := tmpName(args[0])
		if !okCall {
			return refuse("mkdir", p)
		}
		r.Act, r.Path = "mkdir", relPath(p, root)
		return r, true
	case "fset_nt_acl":
		// "path [the new security descriptor as SDDL]"; seen with 4.22: "path []"
		if len(args) < 1 {
			return AuditRecord{}, false
		}
		p := strings.Join(args, "|")
		if i := strings.LastIndex(p, " ["); i >= 0 && strings.HasSuffix(p, "]") {
			p = p[:i]
		}
		if auditNoise(p) {
			return AuditRecord{}, false
		}
		if !okCall {
			return refuse("permissions", p)
		}
		r.Act, r.Path = "acl", relPath(p, root)
		return r, true
	}
	return AuditRecord{}, false
}

// auditDedup drops a record that repeats one of the last minute (same user, address, share,
// act, paths): Office and Explorer open a file several times for one look. seen is kept
// between batches and pruned here.
func auditDedup(recs []AuditRecord, seen map[string]time.Time) []AuditRecord {
	out := recs[:0]
	var last time.Time
	for _, r := range recs {
		t, _ := time.Parse(time.RFC3339, r.Time)
		if t.After(last) {
			last = t
		}
		k := strings.Join([]string{r.User, r.IP, r.Share, r.Act, r.Path, r.To}, "\x00")
		if p, ok := seen[k]; ok && t.Sub(p) < time.Minute && t.Sub(p) >= 0 {
			continue
		}
		seen[k] = t
		out = append(out, r)
	}
	for k, t := range seen {
		if last.Sub(t) >= time.Minute {
			delete(seen, k)
		}
	}
	return out
}

// auditShapeKeep: how long auditShape remembers a folder and a change of permissions.
const auditShapeKeep = 10 * time.Minute

// auditShape is what one line cannot tell (docs/15), over the lines in order; folders and acls
// are kept between batches. recs and kinds are parseAuditLineKind's.
//   - Explorer opens folders without saying "folder" (the share's root at every connect, a new
//     folder right after making it): an open of the root, of a path that was made or entered as
//     a folder a moment ago, or of what isDir says is a folder, is no record.
//   - Windows writes the permissions of a folder and then of everything in it, one by one. A
//     change under a path the same user changed within auditShapeKeep (before it, or anywhere
//     in this batch: the order of the lines is not relied on) is marked "below"; auditStore
//     drops it when the ACL says it only got what came down (auditOwnChanged).
func auditShape(recs []AuditRecord, kinds []int, folders, acls map[string]time.Time, isDir func(share, path string) bool) []AuditRecord {
	who := func(r AuditRecord) string {
		return strings.ToLower(r.Share) + "\x00" + r.User + "\x00" + r.IP + "\x00"
	}
	at := func(r AuditRecord) time.Time { t, _ := time.Parse(time.RFC3339, r.Time); return t }
	batch := map[string][]time.Time{}
	for _, r := range recs {
		if r.Act == "acl" {
			batch[who(r)+r.Path] = append(batch[who(r)+r.Path], at(r))
		}
	}
	out := recs[:0]
	var last time.Time
	for i, r := range recs {
		t := at(r)
		if t.After(last) {
			last = t
		}
		k := strings.ToLower(r.Share) + "\x00"
		switch {
		case kinds[i] == lineDir:
			folders[k+r.Path] = t
			continue
		case r.Act == "mkdir":
			folders[k+r.Path] = t
		case r.Act == "rename":
			if _, ok := folders[k+r.Path]; ok {
				delete(folders, k+r.Path)
				folders[k+r.To] = t
			}
		case kinds[i] == lineOpen:
			if _, ok := folders[k+r.Path]; ok || r.Path == "" || isDir(r.Share, r.Path) {
				folders[k+r.Path] = t
				continue
			}
		case r.Act == "acl":
			w := who(r)
			for p := r.Path; p != "" && !r.below; {
				p = p[:max(strings.LastIndexByte(p, '/'), 0)]
				if was, ok := acls[w+p]; ok && t.Sub(was) < auditShapeKeep {
					acls[w+p] = t // the run goes on
					r.below = true
				}
				for _, o := range batch[w+p] {
					if d := t.Sub(o); d < auditShapeKeep && d > -auditShapeKeep {
						r.below = true
					}
				}
			}
			acls[w+r.Path] = t
		}
		out = append(out, r)
	}
	for _, m := range []map[string]time.Time{folders, acls} {
		for k, t := range m {
			if last.Sub(t) >= auditShapeKeep {
				delete(m, k)
			}
		}
	}
	return out
}

// aclOwn is the part of an ACL that is the path's own: its named entries that did not come
// down from above, as one string.
func aclOwn(lines []string) string {
	var own []string
	for _, a := range parseACL(lines) {
		if a.named() && !a.inherited() {
			own = append(own, a.String())
		}
	}
	return strings.Join(own, " ")
}

// auditOwnChanged says whether a change of permissions marked "below" is a record after all:
// only when the path's own entries are not what they were the last time it was looked at (a
// path never looked at: when it has any). own remembers them, by share and path, while keelnasd
// runs. So what a folder hands down to everything in it is one record, the folder's, and
// somebody given a folder further down right after it is another (docs/15 section 8.3).
func auditOwnChanged(own map[string]string, r AuditRecord, lines []string) bool {
	if len(own) > 20000 {
		clear(own)
	}
	k := strings.ToLower(r.Share) + "\x00" + r.Path
	now := aclOwn(lines)
	was, known := own[k]
	own[k] = now
	if !r.below {
		return true
	}
	if known {
		return was != now
	}
	return now != ""
}

// aclSummary is an ACL (getfacl's entry lines) as a record's detail: the named entries, "name=rw"
// (read and write), "=ro", "=full" (may change the permissions too) or "=special", a refusal as
// "deny name"; a group is "@name". Entries of its own first; "inherited:" before those from above.
func aclSummary(lines []string) string {
	var own, inh []string
	for _, a := range parseACL(lines) {
		if !a.named() {
			continue
		}
		has := func(c string) bool { return strings.Contains(a.perm, c) }
		n := shareName(a.who)
		switch {
		case a.kind != "allow":
			n = "deny " + n
		case has("C"):
			n += "=full"
		case has("r") && has("w") && has("x"):
			n += "=rw"
		case has("r") && has("x") && !has("w") && !has("p"):
			n += "=ro"
		default:
			n += "=special"
		}
		if a.inherited() {
			inh = append(inh, n)
		} else {
			own = append(own, n)
		}
	}
	d := strings.Join(own, ", ")
	if len(inh) > 0 {
		if d != "" {
			d += "; "
		}
		d += "inherited: " + strings.Join(inh, ", ")
	}
	return d
}

// listSummary is a share's list in aclSummary's words.
func listSummary(sh Share) string {
	var d []string
	for _, n := range sh.RW {
		if !slices.Contains(sh.Managers, n) {
			d = append(d, n+"=rw")
		}
	}
	for _, n := range sh.RO {
		d = append(d, n+"=ro")
	}
	for _, n := range sh.Managers {
		d = append(d, n+"=full")
	}
	return strings.Join(d, ", ")
}

// auditNote records a change of permissions made through keelNAS's own API (the share's list,
// a folder's) in the share's records: who is keel's user (X-Keel-User), no address.
func (s *Server) auditNote(sh Share, r *http.Request, path, detail string) {
	if !sh.Audit {
		return
	}
	who := r.Header.Get("X-Keel-User")
	if who == "" {
		who = "keel"
	}
	rec := AuditRecord{Time: s.now().UTC().Format(time.RFC3339), User: who, Share: sh.Name, Act: "acl", Path: path, Detail: "set in keelNAS: " + detail}
	if err := s.auditAppend(sh, []AuditRecord{rec}); err != nil {
		s.Log.Printf("audit: %v", err)
	}
}

// auditAppend adds records to a share's day files.
func (s *Server) auditAppend(sh Share, recs []AuditRecord) error {
	dir := s.auditDir(sh)
	if dir == "" {
		return fmt.Errorf("share %s: its pool is not mounted, records dropped", sh.Name)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	days := map[string][]byte{}
	for _, r := range recs {
		j, _ := json.Marshal(r)
		days[r.Time[:10]] = append(append(days[r.Time[:10]], j...), '\n')
	}
	var errs []string
	for day, lines := range days {
		f, err := os.OpenFile(filepath.Join(dir, day+".jsonl"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if _, err := f.Write(lines); err != nil {
			errs = append(errs, err.Error())
		}
		f.Close()
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// auditDir is where a share's records are kept on its pool ("" when the pool is not mounted).
func (s *Server) auditDir(sh Share) string {
	mp := s.poolMountpoint(PoolOf(sh.Dataset))
	if mp == "" {
		return ""
	}
	return filepath.Join(mp, copyDir, "audit", sh.Name)
}

// auditRename moves a share's records to its new name's directory (the share was renamed,
// docs/12) and remembers the old name for the lines Samba has written under it. The records
// themselves keep the name the share had when they were written.
func (s *Server) auditRename(from, to Share) error {
	s.hmu.Lock()
	if s.auditWas == nil {
		s.auditWas = map[string]string{}
	}
	delete(s.auditWas, strings.ToLower(to.Name))
	if !strings.EqualFold(from.Name, to.Name) {
		s.auditWas[strings.ToLower(from.Name)] = to.Name
	}
	s.hmu.Unlock()
	a, b := s.auditDir(from), s.auditDir(to)
	if a == "" || a == b {
		return nil
	}
	if _, err := os.Stat(a); err != nil {
		return nil // no records yet
	}
	if _, err := os.Stat(b); err == nil && !strings.EqualFold(from.Name, to.Name) {
		// records of an earlier share of that name: keep them beside, never mix or lose them
		if err := os.Rename(b, b+".before-"+s.now().Format("20060102-150405")); err != nil {
			return err
		}
	}
	return os.Rename(a, b)
}

// auditOn: some share has audit on.
func auditOn(st *State) bool {
	return slices.ContainsFunc(st.Shares, func(sh Share) bool { return sh.Audit })
}

// ensureAuditSyslog makes syslogd write LOCAL5 to auditLog (once; it reloads syslogd when it
// changed something). Called from apply and the tick.
func (s *Server) ensureAuditSyslog(st *State) error {
	if !auditOn(st) {
		return nil
	}
	want := []byte(fmt.Sprintf(auditSyslogText, auditLog))
	changed := false
	if have, err := s.Sys.ReadFile(auditSyslogConf); err != nil || !bytes.Equal(have, want) {
		if err := s.Sys.WriteFile(auditSyslogConf, want, 0o644); err != nil {
			return err
		}
		changed = true
	}
	// syslogd opens the file without creating it
	if _, err := os.Stat(auditLog); errors.Is(err, fs.ErrNotExist) {
		if err := os.WriteFile(auditLog, nil, 0o600); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		if _, err := s.Sys.Run("", "service", "syslogd", "reload"); err != nil {
			return err
		}
		s.Log.Printf("audit: syslogd writes the access records to %s", auditLog)
	}
	return nil
}

// auditTick (every minute): the file syslogd writes is set aside (renamed, syslogd told to open
// a new one) and read at once; what syslogd still wrote to it before it reopened is read at the
// next tick, from where this one stopped (the place is kept in a file beside it, so a restart
// of keelnasd reads nothing twice). A record is there a minute after the act at the latest
// (it was two: docs/15 section 8.3).
func (s *Server) auditTick(t time.Time) {
	s.mu.Lock()
	st := s.st.Clone()
	s.mu.Unlock()
	if err := s.ensureAuditSyslog(st); err != nil {
		s.Log.Printf("audit: %v", err)
	}
	work := auditLog + ".work"
	// read stores the whole lines after the place kept and returns the new place
	read := func() (int64, bool) {
		b, err := os.ReadFile(work)
		if err != nil {
			return 0, false
		}
		var off int64
		if o, err := os.ReadFile(work + ".at"); err == nil {
			off, _ = strconv.ParseInt(strings.TrimSpace(string(o)), 10, 64)
		}
		if off < 0 || off > int64(len(b)) {
			off = 0
		}
		end := int64(bytes.LastIndexByte(b, '\n') + 1)
		if end > off {
			if err := s.auditStore(st, b[off:end]); err != nil {
				s.Log.Printf("audit: %v", err)
			}
			off = end
		}
		return off, true
	}
	if _, ok := read(); ok {
		os.Remove(work)
		os.Remove(work + ".at")
	}
	if fi, err := os.Stat(auditLog); err == nil && fi.Size() > 0 {
		if err := os.Rename(auditLog, work); err == nil {
			os.WriteFile(auditLog, nil, 0o600)
			if _, err := s.Sys.Run("", "service", "syslogd", "reload"); err != nil {
				s.Log.Printf("audit: %v", err)
			}
			if off, ok := read(); ok {
				os.WriteFile(work+".at", []byte(strconv.FormatInt(off, 10)), 0o600)
			}
		}
	}
	if t.Hour() == 4 && t.Minute() == 10 {
		s.auditPrune(st, t)
	}
}

// auditStore parses syslogd's lines and appends the records to each share's day files.
func (s *Server) auditStore(st *State, b []byte) error {
	roots := map[string]string{}
	byName := map[string]Share{}
	ds := s.datasets()
	for _, sh := range st.Shares {
		k := strings.ToLower(sh.Name)
		// where keelNAS mounts a dataset it made; the name of the share may be another (docs/12)
		roots[k] = SharePath(sh.Dataset[strings.LastIndexByte(sh.Dataset, '/')+1:])
		if mp := ds[sh.Dataset].Mountpoint; strings.HasPrefix(mp, "/") {
			roots[k] = mp
		}
		byName[k] = sh
	}
	// a share that was renamed a moment ago: Samba's lines of that minute have the old name
	s.hmu.Lock()
	for old, now := range s.auditWas {
		if sh := st.Share(now); sh != nil && byName[old].Name == "" {
			roots[old], byName[old] = roots[strings.ToLower(sh.Name)], *sh
		}
	}
	s.hmu.Unlock()
	now := s.now()
	var recs []AuditRecord
	var kinds []int
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if r, kind, ok := parseAuditLineKind(sc.Text(), now.In(time.Local), roots); ok {
			recs, kinds = append(recs, r), append(kinds, kind)
		}
	}
	if s.auditSeen == nil {
		s.auditSeen, s.auditFolders, s.auditACLs = map[string]time.Time{}, map[string]time.Time{}, map[string]time.Time{}
	}
	onDisk := func(share, path string) string {
		if root := roots[strings.ToLower(share)]; root != "" {
			return filepath.Join(root, filepath.FromSlash(path))
		}
		return ""
	}
	recs = auditShape(recs, kinds, s.auditFolders, s.auditACLs, func(share, path string) bool {
		fi, err := os.Stat(onDisk(share, path))
		return err == nil && fi.IsDir()
	})
	recs = auditDedup(recs, s.auditSeen)
	// what the permissions are now (a minute later at most), for the changes that are left
	var aclAt []int
	var aclPaths []string
	for i, r := range recs {
		if p := onDisk(r.Share, r.Path); r.Act == "acl" && p != "" {
			aclAt, aclPaths = append(aclAt, i), append(aclPaths, p)
		}
	}
	if len(aclPaths) > 0 {
		if s.auditOwn == nil {
			s.auditOwn = map[string]string{}
		}
		drop := map[int]bool{}
		for j, lines := range s.getACLs(aclPaths) {
			i := aclAt[j]
			recs[i].Detail = aclSummary(lines)
			drop[i] = !auditOwnChanged(s.auditOwn, recs[i], lines)
		}
		kept := recs[:0]
		for i, r := range recs {
			if !drop[i] {
				kept = append(kept, r)
			}
		}
		recs = kept
	}
	out := map[string][]AuditRecord{}
	for _, r := range recs {
		// under the name as it is spelled now, whatever case the line has it in
		if sh, ok := byName[strings.ToLower(r.Share)]; ok {
			r.Share = sh.Name
		}
		out[r.Share] = append(out[r.Share], r)
	}
	var errs []string
	for name, rs := range out {
		sh, ok := byName[strings.ToLower(name)]
		if !ok {
			errs = append(errs, fmt.Sprintf("%d record(s) of share %s, which is gone, dropped", len(rs), name))
			continue
		}
		if err := s.auditAppend(sh, rs); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// auditKeep is how many days the records are kept; 0 = never deleted.
func auditKeep(st *State) int {
	if st.AuditKeepDays == nil {
		return auditKeepDefault
	}
	return *st.AuditKeepDays
}

// auditRoots are the directories that hold the records, one per mounted pool with a share.
func (s *Server) auditRoots(st *State) []string {
	var roots []string
	for _, sh := range st.Shares {
		if dir := s.auditDir(sh); dir != "" && !slices.Contains(roots, filepath.Dir(dir)) {
			roots = append(roots, filepath.Dir(dir))
		}
	}
	return roots
}

// auditPrune removes the day files older than the setting says (auditKeep), also those of
// shares that are gone.
func (s *Server) auditPrune(st *State, t time.Time) {
	keep := auditKeep(st)
	if keep <= 0 {
		return
	}
	limit := t.UTC().AddDate(0, 0, -keep).Format("2006-01-02")
	n := 0
	s.auditFiles(st, func(path, day string, size int64) {
		if day < limit && os.Remove(path) == nil {
			n++
		}
	})
	if n > 0 {
		s.Log.Printf("audit: %d day file(s) from before %s removed (kept %d days)", n, limit, keep)
	}
}

// auditFiles calls f for every day file of records.
func (s *Server) auditFiles(st *State, f func(path, day string, size int64)) {
	for _, root := range s.auditRoots(st) {
		shares, _ := os.ReadDir(root)
		for _, d := range shares {
			if !d.IsDir() {
				continue
			}
			ents, _ := os.ReadDir(filepath.Join(root, d.Name()))
			for _, e := range ents {
				day, ok := strings.CutSuffix(e.Name(), ".jsonl")
				if !ok || len(day) != 10 {
					continue
				}
				if fi, err := e.Info(); err == nil {
					f(filepath.Join(root, d.Name(), e.Name()), day, fi.Size())
				}
			}
		}
	}
}

// AuditSettings is GET /v1/audit/settings: how long the records are kept (keep_days, 0 = never
// deleted) and what is there (bytes: the day files of all shares; oldest: the first day).
type AuditSettings struct {
	KeepDays    int    `json:"keep_days"`
	DefaultDays int    `json:"default_days"`
	Bytes       int64  `json:"bytes"`
	Days        int    `json:"days"` // day files
	Oldest      string `json:"oldest,omitempty"`
}

func (s *Server) auditSettings(st *State) AuditSettings {
	a := AuditSettings{KeepDays: auditKeep(st), DefaultDays: auditKeepDefault}
	s.auditFiles(st, func(_, day string, size int64) {
		a.Bytes += size
		a.Days++
		if a.Oldest == "" || day < a.Oldest {
			a.Oldest = day
		}
	})
	return a
}

func (s *Server) getAuditSettings(r *http.Request) (any, error) {
	s.mu.Lock()
	st := s.st.Clone()
	s.mu.Unlock()
	return s.auditSettings(st), nil
}

// putAuditSettings: {"keep_days": N}, 0 = never deleted. A shorter time takes effect at the
// next 04:10 UTC (auditTick), not at once: a slip can be put right until then.
func (s *Server) putAuditSettings(r *http.Request) (any, error) {
	var req struct {
		KeepDays *int `json:"keep_days"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if req.KeepDays == nil || *req.KeepDays < 0 || *req.KeepDays > auditKeepMax {
		return nil, bad("keep_days: 0 (never deleted) or 1 to %d", auditKeepMax)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st.Clone()
	if auditKeep(st) != *req.KeepDays {
		st.AuditKeepDays = req.KeepDays
		if _, err := s.commit(st); err != nil {
			return nil, err
		}
		s.Log.Printf("audit: records are kept %d days (0 = never deleted), set by %q", *req.KeepDays, r.Header.Get("X-Keel-User"))
	}
	return s.auditSettings(st), nil
}

// AuditQuery is GET /v1/audit's answer.
type AuditQuery struct {
	Records   []AuditRecord `json:"records"`
	Truncated bool          `json:"truncated"` // more matched than limit
	From      string        `json:"from"`
	To        string        `json:"to"`
}

// getAudit: GET /v1/audit?share=&from=YYYY-MM-DD&to=YYYY-MM-DD&user=&act=&q=&limit=
// (dates UTC, both included, default the last 7 days; q: a part of the path, any case),
// newest first.
func (s *Server) getAudit(r *http.Request) (any, error) {
	q := r.URL.Query()
	s.mu.Lock()
	st := s.st.Clone()
	s.mu.Unlock()
	sh := st.Share(q.Get("share"))
	if sh == nil {
		return nil, notFound("no share %q", q.Get("share"))
	}
	now := s.now()
	to, from := now.Format("2006-01-02"), now.AddDate(0, 0, -6).Format("2006-01-02")
	if v := q.Get("to"); v != "" {
		to = v
	}
	if v := q.Get("from"); v != "" {
		from = v
	}
	tt, err1 := time.Parse("2006-01-02", to)
	ft, err2 := time.Parse("2006-01-02", from)
	if err1 != nil || err2 != nil || ft.After(tt) {
		return nil, bad("from and to are dates (YYYY-MM-DD), from not after to")
	}
	if tt.Sub(ft) > auditMaxDays*24*time.Hour {
		return nil, bad("at most %d days at once", auditMaxDays)
	}
	limit := 500
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, bad("limit: a number from 1")
		}
		limit = min(n, auditMaxRecords)
	}
	user, act, needle := q.Get("user"), q.Get("act"), strings.ToLower(q.Get("q"))
	res := AuditQuery{Records: []AuditRecord{}, From: from, To: to}
	dir := s.auditDir(*sh)
	if dir == "" {
		return res, nil
	}
	for d := tt; !d.Before(ft); d = d.AddDate(0, 0, -1) {
		b, err := os.ReadFile(filepath.Join(dir, d.Format("2006-01-02")+".jsonl"))
		if err != nil {
			continue
		}
		lines := bytes.Split(bytes.TrimRight(b, "\n"), []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			var rec AuditRecord
			if json.Unmarshal(lines[i], &rec) != nil {
				continue
			}
			if (user != "" && rec.User != user) || (act != "" && rec.Act != act) ||
				(needle != "" && !strings.Contains(strings.ToLower(rec.Path+"\x00"+rec.To), needle)) {
				continue
			}
			if len(res.Records) == limit {
				res.Truncated = true
				return res, nil
			}
			res.Records = append(res.Records, rec)
		}
	}
	return res, nil
}
