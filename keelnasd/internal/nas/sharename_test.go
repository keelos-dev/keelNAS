package nas

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidShareName(t *testing.T) {
	for n, want := range map[string]bool{
		"Scan": true, "DocumentKanri": true, "Folder01$": true, "files": true, "a_b-c": true,
		"$": false, "a$$": false, "a$b": false, "1a": false, "a b": false, "a.b": false, "": false,
		"Global": false, "HOMES": false, "IPC$": false, "ipc$": false, "Admin$": false, "print$": false,
		"a2345678901234567890123456789012": true, "a2345678901234567890123456789012$": true, "a23456789012345678901234567890123": false,
	} {
		if ValidShareName(n) != want {
			t.Errorf("ValidShareName(%q) = %v", n, !want)
		}
	}
	if LegacyDataset("tank", "Folder01$") != "tank/shares/folder01" || LegacyDataset("tank", "docs") != "tank/shares/docs" {
		t.Error("LegacyDataset")
	}
}

// Share names with upper case and a $ at the end, found in any case, renamed (docs/12).
func TestShareNameCaseAndRename(t *testing.T) {
	s, _, _, ts := newTestServer(t)
	if c, m := do(t, ts, "POST", "/v1/storage", `{"disks":["vtbd1"]}`); c != 200 {
		t.Fatalf("storage: %d %v", c, m)
	}
	do(t, ts, "POST", "/v1/users", `{"name":"alice","password":"x"}`)
	for body, want := range map[string]int{
		`{"name":"Scan","pool":"tank","rw":["alice"]}`:      200,
		`{"name":"Hidden01$","pool":"tank","rw":["alice"]}`: 200,
		`{"name":"Global","pool":"tank","rw":["alice"]}`:    400,
		`{"name":"IPC$","pool":"tank","rw":["alice"]}`:      400,
	} {
		if c, m := do(t, ts, "POST", "/v1/shares", body); c != want {
			t.Fatalf("POST %s: %d (want %d) %v", body, c, want, m)
		}
	}
	if c, m := do(t, ts, "POST", "/v1/shares", `{"name":"scan","pool":"tank","rw":["alice"]}`); c != 409 {
		t.Fatalf("scan beside Scan: %d %v", c, m)
	}
	st := s.State()
	if sh := st.Share("SCAN"); sh == nil || sh.Name != "Scan" || sh.Dataset != "tank/shares/scan" {
		t.Fatalf("Scan: %+v", sh)
	}
	if sh := st.Share("hidden01$"); sh == nil || sh.Dataset != "tank/shares/hidden01" {
		t.Fatalf("Hidden01$: %+v", sh)
	}
	b, _ := s.Sys.ReadFile(SmbConf)
	if !strings.Contains(string(b), "[Scan]\n") || !strings.Contains(string(b), "[Hidden01$]\n") {
		t.Fatalf("smb4.conf:\n%s", b)
	}
	// the path finds the share in any case; the answer has it as it is spelled
	if c, m := do(t, ts, "GET", "/v1/shares/scan/snapshots", ""); c != 200 {
		t.Fatalf("snapshots by another case: %d %v", c, m)
	}
	if c, m := do(t, ts, "PUT", "/v1/shares/SCAN", `{"rw":["alice"]}`); c != 200 || m["name"] != "Scan" {
		t.Fatalf("put by another case: %d %v", c, m)
	}
	// rename: only the case, then another name; not onto another share, not a bad name
	if c, m := do(t, ts, "PUT", "/v1/shares/Scan", `{"name":"SCAN","rw":["alice"]}`); c != 200 || m["name"] != "SCAN" {
		t.Fatalf("case rename: %d %v", c, m)
	}
	if c, m := do(t, ts, "PUT", "/v1/shares/scan", `{"name":"Scanner$","rw":["alice"]}`); c != 200 || m["name"] != "Scanner$" {
		t.Fatalf("rename: %d %v", c, m)
	}
	if c, _ := do(t, ts, "PUT", "/v1/shares/Scanner$", `{"name":"hidden01$","rw":["alice"]}`); c != 409 {
		t.Fatalf("rename onto another share: %d", c)
	}
	if c, _ := do(t, ts, "PUT", "/v1/shares/Scanner$", `{"name":"homes","rw":["alice"]}`); c != 400 {
		t.Fatalf("rename to a reserved name: %d", c)
	}
	st = s.State()
	if sh := st.Share("scanner$"); sh == nil || sh.Dataset != "tank/shares/scan" || st.Share("scan") != nil || len(st.Shares) != 2 {
		t.Fatalf("after the renames: %+v", st.Shares)
	}
	b, _ = s.Sys.ReadFile(SmbConf)
	if !strings.Contains(string(b), "[Scanner$]\n") || strings.Contains(string(b), "[SCAN]") {
		t.Fatalf("smb4.conf after the renames:\n%s", b)
	}
	if c, m := do(t, ts, "DELETE", "/v1/shares/SCANNER$", ""); c != 200 || s.State().Share("Scanner$") != nil {
		t.Fatalf("delete by another case: %d %v", c, m)
	}
}

// A renamed share's records move to the new name's directory; the lines Samba wrote under the
// old name (and in whatever case) still find the share; an older directory of the new name is
// kept beside.
func TestAuditRename(t *testing.T) {
	s, _, pool := auditServer(t)
	old := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = old })
	dir := func(n string) string { return filepath.Join(pool, copyDir, "audit", n) }
	store := func(msg string) {
		t.Helper()
		if err := s.auditStore(s.st, []byte(line("Nov 18 00:31:10", msg)+"\n")); err != nil {
			t.Fatal(err)
		}
	}
	day := filepath.Join("2026-11-18.jsonl")
	count := func(n string) int {
		b, _ := os.ReadFile(filepath.Join(dir(n), day))
		return strings.Count(string(b), "\n")
	}
	store("bob|192.0.2.6|DOCS|unlinkat|ok|/shares/docs/a.txt") // another case than the share's
	if count("docs") != 1 {
		t.Fatalf("stored under docs: %d", count("docs"))
	}
	// an old directory of the new name, from a share that is gone
	os.MkdirAll(dir("Scan$"), 0o700)
	os.WriteFile(filepath.Join(dir("Scan$"), "old.jsonl"), []byte("{}\n"), 0o600)
	from := s.st.Shares[0]
	s.st.Shares[0].Name = "Scan$"
	if err := s.auditRename(from, s.st.Shares[0]); err != nil {
		t.Fatal(err)
	}
	if count("Scan$") != 1 || count("docs") != 0 {
		t.Fatalf("after the rename: Scan$ %d, docs %d", count("Scan$"), count("docs"))
	}
	if m, _ := filepath.Glob(dir("Scan$") + ".before-*/old.jsonl"); len(m) != 1 {
		t.Fatalf("the older records of that name are not kept: %v", m)
	}
	store("bob|192.0.2.6|docs|unlinkat|ok|/shares/docs/b.txt") // Samba had not reloaded yet
	store("bob|192.0.2.6|Scan$|unlinkat|ok|/shares/docs/c.txt")
	if count("Scan$") != 3 || count("docs") != 0 {
		t.Fatalf("lines under the old name: Scan$ %d, docs %d", count("Scan$"), count("docs"))
	}
	b, _ := os.ReadFile(filepath.Join(dir("Scan$"), day))
	if strings.Count(string(b), `"share":"Scan$"`) != 2 || !strings.Contains(string(b), `"path":"b.txt"`) {
		t.Fatalf("records: %s", b)
	}
	// only the case: the same directory on a file system that tells case apart, moved all the same
	from = s.st.Shares[0]
	s.st.Shares[0].Name = "SCAN$"
	if err := s.auditRename(from, s.st.Shares[0]); err != nil || count("SCAN$") != 3 {
		t.Fatalf("case rename: %v, %d", err, count("SCAN$"))
	}
	if len(s.auditWas) != 1 || s.auditWas["docs"] != "Scan$" {
		t.Fatalf("auditWas: %v", s.auditWas)
	}
}
