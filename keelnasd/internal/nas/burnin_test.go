package nas

// Tests of the burn-in (burnin.go, docs/04 section 15.4): a regular file stands for the disk,
// disktest.BurnIn runs in this process, the running state and the results in a temp dir.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"keelnas/pkg/burnjob"
	"keelnas/pkg/disktest"
)

const burnTestSize = 4 << 20

// burnWorld: vtbd0 holds the system (pool zroot), vtbd1 is in pool tank, vtbd2 (S2) is free;
// each disk is a file of burnTestSize bytes in a temp dir (burnDev).
// burnWrongSerial: the disk's node answers with another serial number (a disk swapped in its place)
var burnWrongSerial atomic.Bool

func burnWorld(t *testing.T) (*Server, *httptest.Server, func(string) string) {
	t.Helper()
	s, w, _, ts := newTestServer(t)
	dir := t.TempDir()
	s.StatePath = filepath.Join(dir, "db", "state.json")
	geom := ""
	for i, serial := range []string{"S0", "S1", "S2"} {
		geom += fmt.Sprintf("Geom name: vtbd%d\n   Mediasize: %d (4.0M)\n   descr: TESTDISK\n   ident: %s\n", i, burnTestSize, serial)
	}
	pool := func(name, guid, disk string) string {
		return `"` + name + `":{"name":"` + name + `","state":"ONLINE","pool_guid":` + guid + `,"vdevs":{"` + name + `":{"name":"` + name +
			`","vdev_type":"root","vdevs":{"` + disk + `":{"name":"` + disk + `","vdev_type":"disk","path":"/dev/` + disk + `","state":"ONLINE"}}}}}`
	}
	w.mu.Lock()
	w.status = `{"pools":{` + pool("zroot", "1", "vtbd0") + "," + pool("tank", "2", "vtbd1") + `}}`
	w.extra = func(line string, a []string) (string, error, bool) {
		switch line {
		case "geom disk list":
			return geom, nil, true
		case "zpool list -H -o name,bootfs":
			return "zroot\tzroot/ROOT/default\ntank\t-\n", nil, true
		}
		if n, ok := strings.CutPrefix(line, "diskinfo -s /dev/vtbd"); ok { // the serial checked before writing
			if burnWrongSerial.Load() {
				return "OTHER\n", nil, true
			}
			return "S" + n + "\n", nil, true
		}
		return "", nil, false
	}
	w.mu.Unlock()
	file := func(name string) string { return filepath.Join(dir, name) }
	for i := range 3 {
		b := make([]byte, burnTestSize)
		rand.Read(b)
		os.WriteFile(file(fmt.Sprintf("vtbd%d", i)), b, 0o644)
	}
	oRun, oDev, oBlock := burnRun, burnDev, burnBlock
	oInt, oEvery, oWait, oResEvery := burnInterval, burnStateEvery, burnResumeWait, burnResumeEvery
	t.Cleanup(func() {
		burnRun, burnDev, burnBlock = oRun, oDev, oBlock
		burnInterval, burnStateEvery, burnResumeWait, burnResumeEvery = oInt, oEvery, oWait, oResEvery
	})
	burnRun, burnDev, burnBlock = disktest.BurnIn, file, 64<<10
	burnInterval, burnStateEvery, burnResumeWait, burnResumeEvery = 5*time.Millisecond, time.Millisecond, 0, time.Millisecond
	return s, ts, file
}

// burnWait waits until no burn-in runs on disk name.
func burnWait(t *testing.T, s *Server, name string) {
	t.Helper()
	for range 2000 {
		if !s.burning(name) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("still running")
}

// burnChecks: GET …/checks of disk name.
func burnChecks(t *testing.T, ts *httptest.Server, name string) []BurnCheck {
	t.Helper()
	resp, err := ts.Client().Get(ts.URL + "/v1/hardware/disks/" + name + "/checks")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var l []BurnCheck
	if err := json.NewDecoder(resp.Body).Decode(&l); err != nil || resp.StatusCode != 200 {
		t.Fatalf("checks of %s: %d %v", name, resp.StatusCode, err)
	}
	return l
}

func TestBurnInRefused(t *testing.T) {
	_, ts, _ := burnWorld(t)
	for _, c := range []struct {
		disk, body string
		code       int
		want       string
	}{
		{"vtbd2", `{}`, 400, "S2"},
		{"vtbd2", `{"confirm":"vtbd2"}`, 400, "not the serial number"},
		{"vtbd2", `{"confirm":"S2","streams":65}`, 400, "at most 64"},
		{"vtbd1", `{"confirm":"S1"}`, 400, "tank"},
		{"vtbd0", `{"confirm":"S0"}`, 400, "keelNAS system"},
		{"vtbd9", `{"confirm":"S9"}`, 404, "no disk"},
	} {
		code, m := do(t, ts, "POST", "/v1/hardware/disks/"+c.disk+"/burnin", c.body)
		if e, _ := m["error"].(string); code != c.code || !strings.Contains(e, c.want) {
			t.Errorf("%s %s: %d %v", c.disk, c.body, code, m)
		}
	}
	// idle: what the start dialog shows
	code, m := do(t, ts, "GET", "/v1/hardware/disks/vtbd2/burnin", "")
	if parts, ok := m["parts"].([]any); code != 200 || m["running"] != false || m["disk"] != "vtbd2" || m["serial"] != "S2" || m["size"] != float64(burnTestSize) ||
		!ok || len(parts) != 0 || m["refused"] != nil {
		t.Errorf("idle vtbd2: %d %v", code, m)
	}
	if _, m := do(t, ts, "GET", "/v1/hardware/disks/vtbd1/burnin", ""); !strings.Contains(fmt.Sprint(m["refused"]), "tank") {
		t.Errorf("idle vtbd1: %v", m)
	}
	if code, _ := do(t, ts, "DELETE", "/v1/hardware/disks/vtbd2/burnin", ""); code != 404 {
		t.Errorf("stop without a run: %d", code)
	}
	if l := burnChecks(t, ts, "vtbd2"); l == nil || len(l) != 0 {
		t.Errorf("checks before a run: %#v", l)
	}
}

// a whole run on the file: all of it zero, the result with both phases and a verdict
func TestBurnInRun(t *testing.T) {
	s, ts, file := burnWorld(t)
	code, m := do(t, ts, "POST", "/v1/hardware/disks/vtbd2/burnin", `{"confirm":"S2","streams":2}`)
	if code != 200 || m["disk"] != "vtbd2" {
		t.Fatalf("start: %d %v", code, m)
	}
	burnWait(t, s, "vtbd2")
	if got, _ := os.ReadFile(file("vtbd2")); !bytes.Equal(got, make([]byte, burnTestSize)) {
		t.Error("the disk is not all zero")
	}
	l := burnChecks(t, ts, "vtbd2")
	if len(l) != 1 || l[0].BurnIn == nil || l[0].Serial != "S2" || l[0].Finished.IsZero() || l[0].Verdict.Level == "" {
		t.Fatalf("%+v", l)
	}
	r := l[0].BurnIn
	if len(r.Phases) != 2 || r.Phases[0].Phase != "write" || r.Phases[1].Phase != "read" || !r.Phases[0].Done || !r.Phases[1].Done ||
		r.Phases[1].NotZero != 0 || r.Stopped || r.Size != burnTestSize || r.Streams != 2 {
		t.Errorf("result %+v", r)
	}
	if l[0].Verdict.Level == disktest.Bad {
		t.Errorf("verdict %+v", l[0].Verdict)
	}
	if _, err := os.Stat(s.burnStore().Path()); !os.IsNotExist(err) {
		t.Errorf("running state left: %v", err)
	}
	// the results outlive keelnasd
	s.burn.mu.Lock()
	s.burn.hist = nil
	s.burn.mu.Unlock()
	if l := burnChecks(t, ts, "vtbd2"); len(l) != 1 || len(l[0].BurnIn.Phases) != 2 {
		t.Errorf("read again: %+v", l)
	}
	if _, m := do(t, ts, "GET", "/v1/hardware/disks/vtbd2/burnin", ""); m["running"] != false {
		t.Errorf("after the end: %v", m)
	}
}

// while it runs the disk is taken (no storage, no second run); stopped, what it saw is kept
func TestBurnInBusyAndStop(t *testing.T) {
	s, ts, _ := burnWorld(t)
	burnRun = func(ctx context.Context, path string, size int64, o disktest.BurnOptions, h disktest.BurnHooks) (disktest.BurnResult, error) {
		h.Phase("write", size)
		ss := []disktest.BurnSample{{T: 1, Dt: 1, Pos: 0.25, MBs: 200, Bytes: 2e8, IOs: 10}}
		h.Sample("write", ss[0])
		h.Bytes(size / 2)
		<-ctx.Done()
		return disktest.BurnResult{Stopped: true, Phases: []disktest.BurnPhase{{Phase: "write", Bytes: size / 2, Total: size, Samples: ss}}}, ctx.Err()
	}
	if code, m := do(t, ts, "POST", "/v1/hardware/disks/vtbd2/burnin", `{"confirm":"S2"}`); code != 200 {
		t.Fatalf("start: %d %v", code, m)
	}
	var m map[string]any
	for range 400 {
		if _, m = do(t, ts, "GET", "/v1/hardware/disks/vtbd2/burnin", ""); m["phase"] == "write" && m["percent"] == 25.0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if m["running"] != true || m["phase"] != "write" || m["percent"] != 25.0 || m["streams"] != 1.0 /* a spinning disk: one stream */ {
		t.Fatalf("running: %v", m)
	}
	if code, _ := do(t, ts, "POST", "/v1/hardware/disks/vtbd2/burnin", `{"confirm":"S2"}`); code != 409 {
		t.Errorf("a second run: %d", code)
	}
	disks, err := s.checkedDisks()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range disks {
		if d.Name != "vtbd2" {
			continue
		}
		if d.Free || d.Content != "burn-in" || !strings.Contains(diskBusy(d), "burnt in") {
			t.Errorf("busy: %+v %q", d, diskBusy(d))
		}
	}
	_, hw := do(t, ts, "GET", "/v1/hardware", "")
	for _, x := range hw["disks"].([]any) {
		d := x.(map[string]any)
		b, _ := d["burn_in"].(map[string]any)
		if (d["name"] == "vtbd2") != (b != nil) || (b != nil && b["percent"] != 25.0) {
			t.Errorf("hardware badge: %v", d)
		}
	}
	if code, m := do(t, ts, "DELETE", "/v1/hardware/disks/vtbd2/burnin", ""); code != 200 || m["stopped"] != "vtbd2" {
		t.Errorf("stop: %d %v", code, m)
	}
	burnWait(t, s, "vtbd2")
	l := burnChecks(t, ts, "vtbd2")
	if len(l) != 1 || l[0].BurnIn == nil || !l[0].BurnIn.Stopped || len(l[0].BurnIn.Phases) != 1 {
		t.Errorf("stopped: %+v", l)
	}
	disks, _ = s.checkedDisks()
	for _, d := range disks {
		if d.Name == "vtbd2" && d.Content == "burn-in" {
			t.Errorf("still taken: %+v", d)
		}
	}
}

// writeBurnState saves sv as a running keelnasd does and forgets it, as a new one starts
func writeBurnState(s *Server, sv burnjob.Saved) {
	s.burnStore().Put(sv)
	s.burnStore().Forget()
}

// keelnasd stopped while writing; the disk came back as vtbd2 (it was vtbd7): it goes on from
// the saved places and ends with all of the disk zero and read back
func TestBurnInResume(t *testing.T) {
	s, ts, file := burnWorld(t)
	b, _ := os.ReadFile(file("vtbd2"))
	pos := []int64{1 << 20, 512 << 10} // stream 0 got past the first MiB
	clear(b[:pos[0]])
	clear(b[burnTestSize/2 : burnTestSize/2+pos[1]])
	os.WriteFile(file("vtbd2"), b, 0o644)
	now := time.Now()
	writeBurnState(s, burnjob.Saved{Key: "S2", Disk: "vtbd7", Serial: "S2", Size: burnTestSize, Streams: 2, Block: 64 << 10, Started: now.Add(-time.Hour), Saved: now.Add(-10 * time.Minute),
		Cur:        &disktest.BurnState{Phase: "write", Pos: pos, T: 300},
		CurSamples: []disktest.BurnSample{{T: 10, Dt: 10, Pos: 0.1, MBs: 50, IOs: 5}}})
	s.BurnResume()
	if !s.burning("vtbd2") {
		t.Fatal("not resumed")
	}
	burnWait(t, s, "vtbd2")
	if got, _ := os.ReadFile(file("vtbd2")); !bytes.Equal(got, make([]byte, burnTestSize)) {
		t.Error("the disk is not all zero after the resumed run")
	}
	l := burnChecks(t, ts, "vtbd2")
	if len(l) != 1 || l[0].BurnIn == nil {
		t.Fatalf("%+v", l)
	}
	r := l[0].BurnIn
	if len(r.Phases) != 2 || !r.Phases[0].Done || !r.Phases[1].Done || r.Phases[1].NotZero != 0 || len(r.Resumes) != 1 || r.Resumes[0].Phase != "write" ||
		!l[0].Started.Equal(now.Add(-time.Hour)) {
		t.Errorf("%+v resumes %+v", r.Phases, r.Resumes)
	}
	if len(s.burnStore().All()) != 0 {
		t.Error("running state left")
	}
}

// a saved run whose disk is gone, or in a pool now, or written to since: kept as interrupted,
// not resumed, its state dropped
func TestBurnInResumeRefused(t *testing.T) {
	s, ts, file := burnWorld(t)
	b := make([]byte, burnTestSize)
	copy(b[512:], "EFI PART")
	os.WriteFile(file("vtbd2"), b, 0o644)
	cur := &disktest.BurnState{Phase: "write", Pos: []int64{1 << 20, 0}, T: 30}
	for _, k := range []string{"S9", "S1", "S2"} {
		writeBurnState(s, burnjob.Saved{Key: k, Disk: "vtbd5", Serial: k, Size: burnTestSize, Streams: 2, Block: 64 << 10, Started: time.Now(), Saved: time.Now(), Cur: cur})
	}
	s.BurnResume()
	for _, n := range []string{"vtbd1", "vtbd2"} {
		if s.burning(n) {
			t.Errorf("%s started", n)
		}
	}
	s.burn.mu.Lock()
	gone := s.burn.hist["S9"]
	s.burn.mu.Unlock()
	for k, l := range map[string][]BurnCheck{"not there": gone, "tank": burnChecks(t, ts, "vtbd1"), "written to while": burnChecks(t, ts, "vtbd2")} {
		if len(l) != 1 || l[0].BurnIn == nil || !strings.Contains(l[0].BurnIn.Interrupted, k) || l[0].BurnIn.InterruptPhase != "write" ||
			l[0].BurnIn.InterruptPos != 0.25 || l[0].Verdict.Level != disktest.Warn {
			t.Errorf("%s: %+v", k, l)
		}
	}
	if len(s.burnStore().All()) != 0 {
		t.Error("running state left")
	}
	if got, _ := os.ReadFile(file("vtbd2")); string(got[512:520]) != "EFI PART" {
		t.Error("the disk was written")
	}
}

// only the newest burnCurvesKeep results keep their samples, burnKeep results at all
func TestBurnCurvesKept(t *testing.T) {
	s, _, _ := burnWorld(t)
	for range burnKeep + 2 {
		s.burnAdd(BurnCheck{Disk: "vtbd2", Serial: "S2", BurnIn: &burnjob.Result{BurnResult: disktest.BurnResult{Phases: []disktest.BurnPhase{{Samples: []disktest.BurnSample{{T: 1}}}}}}})
	}
	l := s.burn.hist["S2"]
	with := 0
	for _, c := range l {
		if len(c.BurnIn.Phases[0].Samples) > 0 {
			with++
		}
	}
	if len(l) != burnKeep || with != burnCurvesKeep {
		t.Errorf("%d results, %d with curves", len(l), with)
	}
}

// getJSON: GET path into v
func getJSON(t *testing.T, ts *httptest.Server, path string, v any) {
	t.Helper()
	resp, err := ts.Client().Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil || resp.StatusCode != 200 {
		t.Fatalf("%s: %d %v", path, resp.StatusCode, err)
	}
}

// the overview (keel's comparison page): each disk's newest burn-in, present or not, the running
// one live with its earlier results counted; and a disk's results by serial number
func TestBurnInList(t *testing.T) {
	s, ts, _ := burnWorld(t)
	var l []burnjob.Summary
	getJSON(t, ts, "/v1/hardware/burnins", &l)
	if l == nil || len(l) != 0 {
		t.Fatalf("before any: %#v", l)
	}
	t0 := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	gone := func(at time.Time) BurnCheck {
		return BurnCheck{Disk: "vtbd5", Serial: "S9", Model: "OLD", Started: at, Finished: at.Add(time.Hour), Verdict: disktest.Verdict{Level: disktest.Bad},
			BurnIn: &burnjob.Result{BurnResult: disktest.BurnResult{Size: burnTestSize, Stopped: true, Phases: []disktest.BurnPhase{{Phase: "write", Bytes: 1, Total: 2}}}}}
	}
	s.burnAdd(gone(t0))
	s.burnAdd(gone(t0.Add(2 * time.Hour)))
	s.burnAdd(BurnCheck{Disk: "vtbd2", Serial: "S2", Model: "TESTDISK", Started: t0, Finished: t0.Add(time.Hour), Verdict: disktest.Verdict{Level: disktest.OK},
		BurnIn: &burnjob.Result{BurnResult: disktest.BurnResult{Size: burnTestSize, Phases: []disktest.BurnPhase{{Phase: "write", Done: true}, {Phase: "read", Done: true}}}}})
	getJSON(t, ts, "/v1/hardware/burnins", &l)
	if len(l) != 2 {
		t.Fatalf("%+v", l)
	}
	g, h := l[0], l[1] // newest first: S9's started later
	if g.Serial != "S9" || g.Disk != "" || g.DiskThen != "vtbd5" || g.State != "stopped" || g.Older != 1 || g.Model != "OLD" || g.Verdict == nil || g.Verdict.Level != disktest.Bad ||
		len(g.Phases) != 1 || g.Phases[0].Percent != 50 {
		t.Errorf("gone %+v", g)
	}
	if h.Serial != "S2" || h.Disk != "vtbd2" || h.State != "done" || h.Older != 0 || h.DurationS != 3600 {
		t.Errorf("here %+v", h)
	}
	// a run on vtbd2 now: shown live, the finished one counted as older
	burnRun = func(ctx context.Context, path string, size int64, o disktest.BurnOptions, h disktest.BurnHooks) (disktest.BurnResult, error) {
		h.Phase("write", size)
		h.Sample("write", disktest.BurnSample{T: 1, Dt: 1, Pos: 0.25, MBs: 200, Bytes: 2e8})
		h.Bytes(size / 2)
		<-ctx.Done()
		return disktest.BurnResult{Stopped: true}, ctx.Err() // no phase: not kept
	}
	if code, m := do(t, ts, "POST", "/v1/hardware/disks/vtbd2/burnin", `{"confirm":"S2"}`); code != 200 {
		t.Fatalf("start: %d %v", code, m)
	}
	t.Cleanup(func() { do(t, ts, "DELETE", "/v1/hardware/disks/vtbd2/burnin", ""); burnWait(t, s, "vtbd2") })
	var run burnjob.Summary
	for range 400 {
		l = nil // decoded afresh: a reused element keeps the fields the JSON leaves out
		getJSON(t, ts, "/v1/hardware/burnins", &l)
		for _, x := range l {
			if x.Serial == "S2" {
				run = x
			}
		}
		if len(run.Phases) == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(l) != 2 || run.State != "running" || run.Disk != "vtbd2" || run.Older != 1 || run.Model != "TESTDISK" || run.Verdict != nil ||
		len(run.Phases) != 1 || run.Phases[0].Percent != 25 {
		t.Errorf("running %+v of %d", run, len(l))
	}
	// by serial number: the gone disk's two, newest first; none of an unknown one
	var cs []BurnCheck
	getJSON(t, ts, "/v1/hardware/burnins/S9", &cs)
	if len(cs) != 2 || !cs[0].Started.After(cs[1].Started) || cs[0].BurnIn == nil {
		t.Errorf("S9 %+v", cs)
	}
	getJSON(t, ts, "/v1/hardware/burnins/S7", &cs)
	if cs == nil || len(cs) != 0 {
		t.Errorf("S7 %#v", cs)
	}
}
