package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCLIMove(t *testing.T) {
	type req struct{ method, path, body string }
	var got []req
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, req{r.Method, r.URL.RequestURI(), string(b)})
		switch {
		case r.URL.Path == "/v1/move/tokens" && r.Method == "POST":
			w.Write([]byte(`{"id":"ab12","token":"kbk1.192.0.2.5:8443.sekret.pin"}`))
		case r.URL.Path == "/v1/move/tokens":
			w.Write([]byte(`{"tokens":[{"id":"ab12","host":"192.0.2.5","allow":"","created":"2026-11-29T00:00:00Z"}],"port":8443,"listening":"[::]:8443"}`))
		case r.URL.Path == "/v1/move/plan":
			w.Write([]byte(`{"ok":false,"pool":"tank","free":100,"estimate":1000,"need":1100,"items":[{"source":"tank/shares/docs","target":"tank/shares/docs","share":"docs","snaps":["a"]}],"passwords_needed":["alice"],"problems":[{"kind":"share","item":"tank/shares/docs","text":"share docs exists here"}]}`))
		case strings.HasPrefix(r.URL.Path, "/v1/moves"):
			w.Write([]byte(`{"id":"c0ffee00","state":"received","source":{"name":"old","host":"192.0.2.5"},"pool":"tank","items":[],"estimate":10,"bytes":10}`))
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer ts.Close()
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		c := &CLI{HTTP: ts.Client(), Base: ts.URL, In: strings.NewReader(""), Out: &out, Err: &errb}
		return c.Run(args), out.String(), errb.String()
	}
	if rc, out, _ := run("move", "token", "add", "--host", "192.0.2.5", "--allow", "192.0.2.9"); rc != 0 || !strings.Contains(out, "kbk1.192.0.2.5:8443") ||
		got[0].body != `{"allow":"192.0.2.9","host":"192.0.2.5"}` {
		t.Errorf("token add: %d %q %+v", rc, out, got)
	}
	if rc, out, _ := run("move", "token", "list"); rc != 0 || !strings.Contains(out, "listening on [::]:8443") || !strings.Contains(out, "ab12") {
		t.Errorf("token list: %d %q", rc, out)
	}
	run("move", "token", "del", "ab12")
	if r := got[len(got)-1]; r.method != "DELETE" || r.path != "/v1/move/tokens/ab12" {
		t.Errorf("token del %+v", r)
	}
	rc, out, e := run("move", "plan", "kbk1.x", "--pool", "tank", "--items", `[{"dataset":"tank/shares/docs","rename":"docs2"}]`)
	if rc != 1 || !strings.Contains(out, "refused (share): share docs exists here") || !strings.Contains(out, "password must be set again: alice") || !strings.Contains(e, "cannot start") {
		t.Errorf("plan: %d %q %q", rc, out, e)
	}
	if r := got[len(got)-1]; r.path != "/v1/move/plan" || !strings.Contains(r.body, `"rename":"docs2"`) || !strings.Contains(r.body, `"pool":"tank"`) {
		t.Errorf("plan request %+v", r)
	}
	if rc, _, _ := run("move", "plan", "kbk1.x", "--items", "nope"); rc != 1 {
		t.Error("bad --items taken")
	}
	if rc, out, _ := run("move", "start", "kbk1.x", "--snapshots", "none"); rc != 0 || !strings.Contains(out, "keelnas move finish c0ffee00") {
		t.Errorf("start: %d %q", rc, out)
	}
	if r := got[len(got)-1]; r.method != "POST" || r.path != "/v1/moves" || !strings.Contains(r.body, `"snapshots":"none"`) || !strings.Contains(r.body, `"remap":false`) {
		t.Errorf("start request %+v", r)
	}
	run("move", "plan", "kbk1.x", "--remap")
	if r := got[len(got)-1]; r.path != "/v1/move/plan" || !strings.Contains(r.body, `"remap":true`) {
		t.Errorf("plan --remap request %+v", r)
	}
	for _, x := range [][2]string{{"finish", "/v1/moves/c0ffee00/finish"}, {"cancel", "/v1/moves/c0ffee00/cancel"}, {"continue", "/v1/moves/c0ffee00/start"}, {"status", "/v1/moves/c0ffee00"}} {
		run("move", x[0], "c0ffee00")
		if r := got[len(got)-1]; r.path != x[1] {
			t.Errorf("%s: %+v", x[0], r)
		}
	}
}

func TestCLIMovePick(t *testing.T) {
	type req struct{ method, path, body string }
	var got []req
	task := `{"id":"c0ffee00","mode":"pick","state":"received","source":{"name":"old"},"pick":{"dataset":"tank/shares/docs","snap":"keelmove-c0ffee00-x","share":"files",` +
		`"items":[{"path":"photos","dir":true,"size":2048,"files":2,"done":true,"bytes":2048}],"check":{"ok":false,"items":[{"path":"photos","ok":false,"problems":1,"first":[{"code":"check.missing","args":["photos/a"],"text":"missing here: photos/a"}],"here_only":2,"here_only_bytes":10,"here_only_first":["photos/old/"]}]}}}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, req{r.Method, r.URL.RequestURI(), string(b)})
		switch {
		case r.URL.Path == "/v1/moves/pick":
			w.Write([]byte(`{"move":` + task + `,"tree":{"path":"","counting":true,"entries":[{"name":"photos","dir":true,"counting":true}]}}`))
		case strings.HasSuffix(r.URL.Path, "/tree"):
			w.Write([]byte(`{"path":"photos","entries":[{"name":"2020","dir":true,"tree_size":2048,"tree_files":2},{"name":"l","link":true}]}`))
		case strings.HasSuffix(r.URL.Path, "/plan"):
			w.Write([]byte(`{"ok":false,"share":"files","owner":"carol","items":[{"path":"photos","size":2048,"files":2}],"selected":2048,"need":2150,"free":100,"problems":[{"kind":"space","text":"not enough space"}]}`))
		case strings.HasSuffix(r.URL.Path, "/changes"):
			w.Write([]byte(`{"same":false,"changes":{"added":{"count":1,"bytes":5,"entries":[{"path":"photos/new"}]},"moved_out":{"count":1,"entries":[{"path":"photos/x","now":"movies/x"}]},"dropped":2}}`))
		default:
			w.Write([]byte(task))
		}
	}))
	defer ts.Close()
	run := func(args ...string) (int, string) {
		var out, errb bytes.Buffer
		c := &CLI{HTTP: ts.Client(), Base: ts.URL, In: strings.NewReader(""), Out: &out, Err: &errb}
		return c.Run(args), out.String()
	}
	if rc, out := run("move", "pick", "kbk1.x", "tank/shares/docs"); rc != 0 || !strings.Contains(out, "counting…") || got[0].body != `{"dataset":"tank/shares/docs","token":"kbk1.x"}` {
		t.Errorf("pick %d %q %+v", rc, out, got)
	}
	if rc, out := run("move", "browse", "c0ffee00", "photos"); rc != 0 || !strings.Contains(out, "2020") || got[len(got)-1].path != "/v1/moves/c0ffee00/tree?path=photos" {
		t.Errorf("browse %d %q %+v", rc, out, got[len(got)-1])
	}
	if rc, out := run("move", "select", "c0ffee00", "photos", "docs/r.txt", "--share", "files", "--owner", "carol"); rc != 1 || !strings.Contains(out, "refused (space)") ||
		got[len(got)-1].body != `{"owner":"carol","paths":["photos","docs/r.txt"],"pool":"","share":"files"}` {
		t.Errorf("select %d %q %+v", rc, out, got[len(got)-1])
	}
	if rc, out := run("move", "pick-start", "c0ffee00", "photos"); rc != 0 || got[len(got)-1].path != "/v1/moves/c0ffee00/start" || !strings.Contains(out, "missing here: photos/a") || !strings.Contains(out, "2 files (10B) only here") ||
		!strings.Contains(out, "keelnas move resend c0ffee00 photos") || !strings.Contains(out, "into share files:") {
		t.Errorf("pick-start %d %q %+v", rc, out, got[len(got)-1])
	}
	if rc, out := run("move", "changes", "c0ffee00"); rc != 0 || !strings.Contains(out, "photos/x -> now movies/x") || !strings.Contains(out, "2 only read") {
		t.Errorf("changes %d %q", rc, out)
	}
	for _, x := range [][3]string{{"check", "/v1/moves/c0ffee00/check", "{}"}, {"rerun", "/v1/moves/c0ffee00/rerun", "{}"}} {
		run("move", x[0], "c0ffee00")
		if r := got[len(got)-1]; r.path != x[1] || r.method != "POST" || r.body != x[2] {
			t.Errorf("%s: %+v", x[0], r)
		}
	}
	run("move", "resend", "c0ffee00", "photos")
	if r := got[len(got)-1]; r.path != "/v1/moves/c0ffee00/resend" || r.body != `{"path":"photos"}` {
		t.Errorf("resend %+v", r)
	}
}
