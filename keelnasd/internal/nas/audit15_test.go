package nas

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// docs/15: what Windows 11's "new folder", then its rename, left in the records of a real
// keelNAS, and what should be left.
func TestAuditShapeNewFolder(t *testing.T) {
	roots := map[string]string{"docs": auditRoot}
	tmp := "/shares/docs/.::TMPNAME:D:2626%4633288472302461200:新しいフォルダー"
	lines := []string{
		line("Nov 18 00:16:45", "kanri|192.0.2.26|docs|connect|ok|docs"),
		line("Nov 18 00:16:45", "kanri|192.0.2.26|docs|create_file|ok|0x100081|file|open|/shares/docs"),
		line("Nov 18 00:16:46", "kanri|192.0.2.26|docs|create_file|ok|0x100081|file|open|."),
		line("Nov 18 00:16:51", "kanri|192.0.2.26|docs|mkdirat|ok|"+tmp),
		line("Nov 18 00:16:51", "kanri|192.0.2.26|docs|renameat|ok|"+tmp+"|/shares/docs/新しいフォルダー"),
		line("Nov 18 00:16:51", "kanri|192.0.2.26|docs|create_file|ok|0x100196|file|open|/shares/docs/新しいフォルダー"),
		line("Nov 18 00:16:54", "kanri|192.0.2.26|docs|renameat|ok|/shares/docs/新しいフォルダー|/shares/docs/TEST"),
		line("Nov 18 00:16:55", "kanri|192.0.2.26|docs|create_file|ok|0x100196|file|open|/shares/docs/TEST"),
		// a folder nobody made or entered a moment ago, but the disk says it is one
		line("Nov 18 00:16:56", "kanri|192.0.2.26|docs|create_file|ok|0x100081|file|open|/shares/docs/古い"),
		// entered as a folder, then opened without saying so
		line("Nov 18 00:16:57", "kanri|192.0.2.26|docs|create_file|ok|0x100081|dir|open|/shares/docs/人事"),
		line("Nov 18 00:16:58", "kanri|192.0.2.26|docs|create_file|ok|0x100081|file|open|/shares/docs/人事"),
		// a file is a file
		line("Nov 18 00:16:59", "kanri|192.0.2.26|docs|create_file|ok|0x120089|file|open|/shares/docs/人事/評価.xlsx"),
		line("Nov 18 00:17:00", "kanri|192.0.2.26|docs|create_file|ok|0x12019f|file|create|/shares/docs/TEST/new.txt"),
	}
	var recs []AuditRecord
	var kinds []int
	for _, l := range lines {
		r, k, ok := parseAuditLineKind(l, auditNow, roots)
		if !ok {
			continue
		}
		recs, kinds = append(recs, r), append(kinds, k)
	}
	folders, acls := map[string]time.Time{}, map[string]time.Time{}
	got := auditShape(recs, kinds, folders, acls, func(_, p string) bool { return p == "古い" })
	var have []string
	for _, r := range got {
		have = append(have, strings.TrimSpace(r.Act+" "+r.Path+" "+r.To))
	}
	want := []string{"connect", "mkdir 新しいフォルダー", "rename 新しいフォルダー TEST", "read 人事/評価.xlsx", "create TEST/new.txt"}
	if strings.Join(have, "|") != strings.Join(want, "|") {
		t.Errorf("records:\n got  %q\n want %q", have, want)
	}
}

func TestAuditShapeACL(t *testing.T) {
	rec := func(ts, user, p string) AuditRecord {
		return AuditRecord{Time: "2026-11-18T" + ts + "Z", User: user, IP: "192.0.2.8", Share: "docs", Act: "acl", Path: p}
	}
	folders, acls := map[string]time.Time{}, map[string]time.Time{}
	shape := func(recs ...AuditRecord) string {
		var out []string
		for _, r := range auditShape(recs, make([]int, len(recs)), folders, acls, func(_, _ string) bool { return false }) {
			if !r.below {
				out = append(out, r.User+":"+r.Path)
			}
		}
		return strings.Join(out, " ")
	}
	// Windows sets the folder, then everything below it; another user's change is his own
	if got := shape(rec("00:31:00", "kanri", "経理"), rec("00:31:00", "kanri", "経理/a.xlsx"), rec("00:31:01", "kanri", "経理/2026/b.xlsx"),
		rec("00:31:02", "bob", "経理/a.xlsx"), rec("00:31:03", "kanri", "経理2/x")); got != "kanri:経理 bob:経理/a.xlsx kanri:経理2/x" {
		t.Errorf("one run: %q", got)
	}
	// the run goes on in the next batch, however long it takes
	if got := shape(rec("00:39:00", "kanri", "経理/c")); got != "" {
		t.Errorf("next batch: %q", got)
	}
	if got := shape(rec("00:48:00", "kanri", "経理/d")); got != "" {
		t.Errorf("a long run: %q", got)
	}
	// long after it, a file below is a change of its own; so is the share's root, and what is
	// below the root is marked, also when its line comes first (docs/15 section 8.3)
	if got := shape(rec("01:10:00", "kanri", "経理/c")); got != "kanri:経理/c" {
		t.Errorf("later: %q", got)
	}
	if got := shape(rec("01:30:01", "kanri", "A"), rec("01:30:01", "kanri", ""), rec("01:30:02", "kanri", "x/y")); got != "kanri:" {
		t.Errorf("the root: %q", got)
	}
}

// What is marked "below" is a record only when the path's own entries changed.
func TestAuditOwnChanged(t *testing.T) {
	own := map[string]string{}
	inh := []string{"user:kanri:rwxpDdaARWcCos:fd----I:allow", "owner@:rwxpDdaARWcCos:fd----I:allow"}
	withX := append([]string{"user:x:r-x---a-R-c---:fd-----:allow"}, inh...)
	r := func(p string, below bool) AuditRecord {
		return AuditRecord{Share: "Docs", Act: "acl", Path: p, below: below}
	}
	for i, c := range []struct {
		r     AuditRecord
		lines []string
		want  bool
	}{
		{r("B", false), inh, true},     // not below anything: always
		{r("B/sub", true), inh, false}, // only what came down
		{r("B", true), withX, true},    // somebody was given B right after the change above it
		{r("B", true), withX, false},   // the change above is handed down once more
		{r("B", true), inh, true},      // x taken out again
		{r("C", true), withX, true},    // never looked at, has entries of its own: recorded once
		{r("C", true), withX, false},
		{r("C", false), withX, true},
	} {
		if got := auditOwnChanged(own, c.r, c.lines); got != c.want {
			t.Errorf("%d %s: %v", i, c.r.Path, got)
		}
	}
}

func TestACLSummary(t *testing.T) {
	got := aclSummary([]string{
		"group:kanri:rwxpDdaARWcCos:fd-----:allow",
		"user:taroy:rwxpDdaARWc--s:fd-----:allow",
		"group:sales:r-x---a-R-c---:fd-----:allow",
		"user:hanakos:r-----a-R-c---:fd-----:allow",
		"user:bad:rwxp----------:fd-----:deny",
		"user:old:rwxpDdaARWc--s:fd----I:allow",
		"owner@:rwxp--aARWcCos:-------:allow",
		"everyone@:------a-R-c--s:-------:allow",
	})
	if want := "@kanri=full, taroy=rw, @sales=ro, hanakos=special, deny bad; inherited: old=rw"; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := aclSummary([]string{"user:old:r-x---a-R-c---:fd----I:allow"}); got != "inherited: old=ro" {
		t.Errorf("inherited only: %q", got)
	}
	if got := listSummary(Share{RW: []string{"a", "@k"}, RO: []string{"b"}, Managers: []string{"@k"}}); got != "a=rw, b=ro, @k=full" {
		t.Errorf("listSummary: %q", got)
	}
}

// A change of permissions gets the list as it is now; one made in keelNAS's page is recorded too;
// the records are kept as long as the setting says.
func TestAuditACLStoreNoteKeep(t *testing.T) {
	s, f, pool := auditServer(t)
	old := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = old })
	inner := f.Handle
	f.Handle = func(cmd, in string) (string, error, bool) {
		if cmd == "getfacl /shares/docs/経理 /shares/docs/経理/a.xlsx" {
			return "# file: /shares/docs/経理\n# owner: kanri\n# group: keelnas\n      user:taroy:rwxpDdaARWc--s:fd-----:allow\n            owner@:rwxp--aARWcCos:-------:allow\n" +
				"# file: /shares/docs/経理/a.xlsx\n# owner: kanri\n# group: keelnas\n      user:taroy:rwxpDdaARWc--s:------I:allow\n", nil, true
		}
		return inner(cmd, in)
	}
	if err := s.auditStore(s.st, []byte(line("Nov 18 00:31:22", "kanri|192.0.2.8|docs|fset_nt_acl|ok|/shares/docs/経理 []")+"\n"+
		line("Nov 18 00:31:22", "kanri|192.0.2.8|docs|fset_nt_acl|ok|/shares/docs/経理/a.xlsx []")+"\n")); err != nil {
		t.Fatal(err)
	}
	r, _ := http.NewRequest("PUT", "/v1/shares/docs", nil)
	r.Header.Set("X-Keel-User", "admin")
	s.auditNote(s.st.Shares[0], r, "", listSummary(s.st.Shares[0]))
	s.auditNote(s.st.Shares[1], r, "", "x") // not recorded: no records for that share
	dir := filepath.Join(pool, copyDir, "audit")
	b, _ := os.ReadFile(filepath.Join(dir, "docs", "2026-11-18.jsonl"))
	want := `{"time":"2026-11-18T00:31:22Z","user":"kanri","ip":"192.0.2.8","share":"docs","act":"acl","path":"経理","detail":"taroy=rw"}
{"time":"2026-11-18T00:40:30Z","user":"admin","ip":"","share":"docs","act":"acl","detail":"set in keelNAS: alice=rw"}
`
	if string(b) != want {
		t.Errorf("records:\n%s\nwant:\n%s", b, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "plain")); err == nil {
		t.Error("a record for a share without records")
	}

	// kept: 365 days when nothing is set; a share that is gone is pruned too; 0 = never
	os.MkdirAll(filepath.Join(dir, "gone"), 0o700)
	olds := []string{filepath.Join(dir, "docs", "2025-11-01.jsonl"), filepath.Join(dir, "gone", "2024-01-01.jsonl")}
	write := func() {
		for _, p := range olds {
			os.WriteFile(p, []byte("{}\n"), 0o600)
		}
	}
	left := func() int {
		n := 0
		for _, p := range olds {
			if _, err := os.Stat(p); err == nil {
				n++
			}
		}
		return n
	}
	write()
	if a := s.auditSettings(s.st); a.KeepDays != 365 || a.Days != 3 || a.Oldest != "2024-01-01" || a.Bytes != int64(len(want))+6 {
		t.Errorf("settings: %+v", a)
	}
	at := time.Date(2026, 11, 19, 4, 10, 0, 0, time.UTC)
	never, two, long := 0, 2, 1000
	s.st.AuditKeepDays = &never
	s.auditTick(at)
	if left() != 2 {
		t.Errorf("never deleted: %d left", left())
	}
	s.st.AuditKeepDays = &long
	s.auditTick(at)
	if left() != 1 {
		t.Errorf("1000 days: %d left", left())
	}
	s.st.AuditKeepDays = nil
	s.auditTick(at)
	if left() != 0 {
		t.Errorf("the default: %d left", left())
	}
	s.st.AuditKeepDays = &two
	s.auditTick(at)
	if _, err := os.Stat(filepath.Join(dir, "docs", "2026-11-18.jsonl")); err != nil {
		t.Error("yesterday's records are gone with 2 days")
	}
}

func TestAPIAuditSettings(t *testing.T) {
	old := auditLog
	auditLog = filepath.Join(t.TempDir(), "keelnas-audit.log")
	t.Cleanup(func() { auditLog = old })
	s, _, _, ts := newTestServer(t)
	if c, m := do(t, ts, "GET", "/v1/audit/settings", ""); c != 200 || m["keep_days"] != 365.0 || m["default_days"] != 365.0 {
		t.Fatalf("default: %d %v", c, m)
	}
	for _, body := range []string{`{}`, `{"keep_days":-1}`, `{"keep_days":36501}`, `{"keep_days":"x"}`} {
		if c, _ := do(t, ts, "PUT", "/v1/audit/settings", body); c != 400 {
			t.Errorf("%s: %d", body, c)
		}
	}
	if c, m := do(t, ts, "PUT", "/v1/audit/settings", `{"keep_days":0}`); c != 200 || m["keep_days"] != 0.0 {
		t.Errorf("never: %d %v", c, m)
	}
	if k := s.State().AuditKeepDays; k == nil || *k != 0 {
		t.Errorf("state: %v", k)
	}
	if c, m := do(t, ts, "PUT", "/v1/audit/settings", `{"keep_days":2555}`); c != 200 || m["keep_days"] != 2555.0 {
		t.Errorf("7 years: %d %v", c, m)
	}
	if c, m := do(t, ts, "GET", "/v1/audit/settings", ""); c != 200 || m["keep_days"] != 2555.0 {
		t.Errorf("read back: %d %v", c, m)
	}
}
