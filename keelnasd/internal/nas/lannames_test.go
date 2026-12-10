package nas

import (
	"strings"
	"testing"

	"keelnas/internal/lanname"
)

func TestValidNames(t *testing.T) {
	got, err := ValidNames([]string{" TestNas05 ", "nas-2"})
	if err != nil || len(got) != 2 || got[0] != "TESTNAS05" || got[1] != "NAS-2" {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range [][]string{{""}, {"sixteen-letters-x"}, {"a_b"}, {"-a"}, {"a-"}, {"12345"}, {"a.b"}, {"a", "A"},
		{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9"}} {
		if _, err := ValidNames(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if got, err := ValidNames(nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no names: %v %v", got, err)
	}
}

func TestNamesAPI(t *testing.T) {
	s, _, _, ts := newTestServer(t)
	if code, m := do(t, ts, "PUT", "/v1/network/names", `{"names":["bad name"]}`); code != 400 {
		t.Fatalf("bad name: %d %v", code, m)
	}
	if code, m := do(t, ts, "PUT", "/v1/network/names", `{"names":["TestNas05","old-fs"]}`); code != 200 {
		t.Fatalf("put: %d %v", code, m)
	}
	if n := s.State().Names; len(n) != 2 || n[0] != "TESTNAS05" || n[1] != "OLD-FS" {
		t.Fatalf("state: %v", n)
	}
	// saved: a new keelnasd reads them and hands them to the responder
	s2, err := NewServer(s.Sys, StatePath, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if st := s2.names.Status(); len(st) != 2 || st[0].Name != "TESTNAS05" || st[0].Answering {
		t.Fatalf("after a restart: %+v", st)
	}
	code, m := do(t, ts, "GET", "/v1/network", "")
	if code != 200 || len(m["names"].([]any)) != 2 || len(m["name_status"].([]any)) != 2 {
		t.Fatalf("get: %d %v", code, m)
	}
	if code, _ := do(t, ts, "PUT", "/v1/network/names", `{"names":[]}`); code != 200 || len(s.State().Names) != 0 || len(s.names.Status()) != 0 {
		t.Fatalf("clear: %d %v", code, s.State().Names)
	}
}

func TestNameAlerts(t *testing.T) {
	a := nameAlerts([]lanname.NameStatus{
		{Name: "A", Answering: true},
		{Name: "B", Conflict: &lanname.Conflict{Address: "192.0.2.9", Via: "llmnr"}},
		{Name: "C", Answering: true, Conflict: &lanname.Conflict{Address: "192.0.2.30", Via: "netbios"}},
	})
	if len(a) != 2 || a[0].Code != "name_conflict" || a[0].Object != "B (192.0.2.9)" || a[1].Object != "C (192.0.2.30)" ||
		!strings.Contains(a[0].Text, "does not answer") || strings.Contains(a[1].Text, "does not answer") {
		t.Fatalf("%+v", a)
	}
}
