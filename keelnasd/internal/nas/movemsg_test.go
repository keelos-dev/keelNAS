package nas

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func toAny(l []string) []any {
	out := make([]any, len(l))
	for i, x := range l {
		out[i] = x
	}
	return out
}

// pageWords: the page's word tables (en, zh, ja), read from page.js.
func pageWords(t *testing.T) map[string]map[string]string {
	t.Helper()
	b, err := os.ReadFile("page/page.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "const words = {")
	j := strings.Index(s[i:], "\n};\n")
	if i < 0 || j < 0 {
		t.Fatal("no word tables in page.js")
	}
	var w map[string]map[string]string
	if err := json.Unmarshal([]byte(s[i+len("const words = "):i+j+2]), &w); err != nil {
		t.Fatalf("the word tables: %v", err)
	}
	return w
}

var placeholderRE = regexp.MustCompile(`\{\d\}`)

func placeholders(s string) string {
	l := slices.Compact(slices.Sorted(slices.Values(placeholderRE.FindAllString(s, -1))))
	return strings.Join(l, "")
}

// Every code the Go side can emit has its words in en, zh and ja, with the placeholders of its
// arguments; every code used in the code is in moveMsgs; the page's other moving words agree
// in their placeholders too.
func TestMoveMsgWords(t *testing.T) {
	w := pageWords(t)
	for code, f := range moveMsgs {
		n := strings.Count(f, "%s")
		if strings.Count(f, "%")-2*strings.Count(f, "%%") != n {
			t.Errorf("%s: only %%s in %q", code, f)
		}
		want := ""
		for i := 0; i < n; i++ {
			want += fmt.Sprintf("{%d}", i)
		}
		for _, l := range []string{"en", "zh", "ja"} {
			v, ok := w[l]["nas.mv.msg."+code]
			if !ok {
				t.Errorf("%s: no words for %s", l, code)
			} else if placeholders(v) != want {
				t.Errorf("%s %s: placeholders %q, want %q", l, code, placeholders(v), want)
			}
		}
	}
	for k := range w["en"] {
		if c, ok := strings.CutPrefix(k, "nas.mv.msg."); ok {
			if _, ok := moveMsgs[c]; !ok {
				t.Errorf("words for %s, which the Go side does not have", c)
			}
		}
		if !strings.HasPrefix(k, "nas.mv.") {
			continue
		}
		for _, l := range []string{"zh", "ja"} {
			if v, ok := w[l][k]; !ok {
				t.Errorf("%s: no %s", l, k)
			} else if placeholders(v) != placeholders(w["en"][k]) {
				t.Errorf("%s %s: placeholders %q, en %q", l, k, placeholders(v), placeholders(w["en"][k]))
			}
		}
	}
	// the codes in the code (mvMsg, mvErrf, the plans' prob)
	use := regexp.MustCompile(`(?:mvMsg|mvErrf)\("([^"]+)"|prob\("[a-z]+", [^,()]+(?:\([^()]*\))?, "([^"]+)"`)
	files, _ := filepath.Glob("*.go")
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range use.FindAllStringSubmatch(string(b), -1) {
			c := m[1] + m[2]
			seen++
			if _, ok := moveMsgs[c]; !ok {
				t.Errorf("%s: code %s is not in moveMsgs", f, c)
			}
		}
	}
	if seen < len(moveMsgs) {
		t.Errorf("found %d uses of %d codes: the pattern misses some", seen, len(moveMsgs))
	}
}

// A tasks file of a keelnasd from before the codes has its notes as strings.
func TestMoveMsgOldNotes(t *testing.T) {
	var task MoveTask
	if err := json.Unmarshal([]byte(`{"id":"a","notes":["apply: x"],"pick":{"check":{"items":[{"path":"p","first":["missing here: p/a"]}]}}}`), &task); err != nil {
		t.Fatal(err)
	}
	if len(task.Notes) != 1 || task.Notes[0].Text != "apply: x" || task.Notes[0].Code != "" || task.Pick.Check.Items[0].First[0].Text != "missing here: p/a" {
		t.Errorf("%+v", task)
	}
	m := mvMsg("uid.name", "alice", 2001, 2002)
	if b, _ := json.Marshal(m); string(b) != `{"code":"uid.name","args":["alice","2001","2002"],"text":"user alice is uid 2001 on the source and uid 2002 here (remap: the owners are changed to the numbers here after the move)"}` {
		t.Errorf("%s", b)
	}
}

// The live numbers: the running item's bytes go into the view as they come; the task's are
// the sum of its items'.
func TestMoveProgress(t *testing.T) {
	p := newProg()
	one := &MoveTask{Items: []MoveItem{{Bytes: 1000}, {Bytes: 0}}}
	p.at(1, 300)
	p.overlay(one)
	if one.Items[1].Bytes != 300 || one.Bytes != 1300 {
		t.Errorf("mode 1 %+v", one)
	}
	two := &MoveTask{Mode: modePick, Pick: &MovePick{Items: []PickItem{{Size: 10, Bytes: 10, Done: true}, {Size: 500}}, RerunBytes: 7}}
	p.at(1, 800) // more than its size (a file grew while it was read): not more than the item
	p.overlay(two)
	if two.Pick.Items[1].Bytes != 500 || two.Bytes != 510 || two.Pick.RerunBytes != 7 {
		t.Errorf("mode 2 %+v", two.Pick)
	}
	p.rerun.Store(99)
	p.idle()
	p.overlay(two)
	if two.Pick.RerunBytes != 7 {
		t.Errorf("idle %+v", two.Pick)
	}
	p.rerun.Store(42)
	p.overlay(two)
	if two.Pick.RerunBytes != 42 {
		t.Errorf("rerun %+v", two.Pick)
	}
}

// The source's move snapshots in the task's view: a source that does not answer never fails
// the view; the last numbers stay with the error; the answer is used for mvSnapsTTL.
func TestMoveSnapsUnreachable(t *testing.T) {
	ds, _, dts, _ := moveTarget(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close() // nobody there
	task := &MoveTask{ID: "abc", Mode: modePick, State: "received", Created: "x", Pick: &MovePick{Items: []PickItem{}}, Notes: []moveMsg{},
		Source: MoveSource{Host: "127.0.0.1", Port: port, Secret: "s", Pin: strings.Repeat("0", 64)}}
	ds.mvPut(task)
	ds.mv.mu.Lock()
	ds.mv.snaps["abc"] = mvSnapsCache{seen: mvSnapsSeen{Used: 77, Count: 1, Time: "earlier"}, at: ds.now().Add(-time.Hour)}
	ds.mv.mu.Unlock()
	c, m := do(t, dts, "GET", "/v1/moves/abc", ``)
	sn, _ := m["source_snaps"].(map[string]any)
	if c != 200 || sn == nil || sn["used"] != float64(77) || sn["time"] != "earlier" || sn["error"] == nil {
		t.Fatalf("view %d %v", c, m)
	}
	// within the TTL: not asked again, the list has it too
	ds.mv.mu.Lock()
	ds.mv.snaps["abc"] = mvSnapsCache{seen: mvSnapsSeen{Used: 5}, at: ds.now()}
	ds.mv.mu.Unlock()
	if _, m := do(t, dts, "GET", "/v1/moves", ``); !strings.Contains(fmt.Sprint(m), "source_snaps:map[count:0 used:5]") {
		t.Errorf("list %v", m)
	}
	// finished tasks do not ask
	ds.mvEdit("abc", func(x *MoveTask) error { x.State = "done"; return nil })
	ds.mv.mu.Lock()
	delete(ds.mv.snaps, "abc")
	ds.mv.mu.Unlock()
	if _, m := do(t, dts, "GET", "/v1/moves/abc", ``); m["source_snaps"] != nil {
		t.Errorf("done %v", m)
	}
}
