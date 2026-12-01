package burnjob

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"keelnas/pkg/disktest"
)

// a finished run: its state from how it ended, the phases' numbers, the curves thinned, the
// service's gaps without the queue's waits
func TestSummaryOf(t *testing.T) {
	t0 := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	ss := make([]disktest.BurnSample, 700)
	for i := range ss {
		ss[i] = disktest.BurnSample{T: float64(i), Dt: 10, Pos: float64(i+1) / 700, MBs: 200, Bytes: 2e9}
	}
	r := func(f func(*Result)) *Result {
		x := &Result{BurnResult: disktest.BurnResult{Size: 1 << 30, QueueS: 30, Resumes: []disktest.BurnResume{{GapS: 60}, {GapS: 30, Why: "queued"}},
			Phases: []disktest.BurnPhase{{Phase: "write", Done: true, Bytes: 1 << 30, Total: 1 << 30, AvgMBs: 200, Samples: ss, Stalls: []disktest.BurnStall{{}, {}}},
				{Phase: "read", Done: true, Bytes: 1 << 29, Total: 1 << 30}}}}
		if f != nil {
			f(x)
		}
		return x
	}
	v := disktest.Verdict{Level: "ok", Findings: []disktest.Finding{}}
	s := SummaryOf("S1", "M1", "da3", t0, t0.Add(2*time.Hour), v, r(nil))
	if s.Serial != "S1" || s.Model != "M1" || s.DiskThen != "da3" || s.Disk != "" || s.State != "done" || s.Size != 1<<30 || s.DurationS != 7200 ||
		s.GapS != 60 || s.QueueS != 30 || s.Resumes != 2 || s.Verdict == nil || s.Verdict.Level != "ok" || s.Older != 0 {
		t.Errorf("%+v", s)
	}
	if len(s.Phases) != 2 || len(s.Phases[0].Samples) != SummarySamples || s.Phases[0].Stalls != 2 || s.Phases[0].Percent != 100 ||
		s.Phases[1].Percent != 50 || s.Phases[1].Samples == nil {
		t.Errorf("phases %+v", s.Phases)
	}
	for want, f := range map[string]func(*Result){
		"interrupted": func(x *Result) { x.Interrupted, x.Stopped = "gone", true },
		"dropped":     func(x *Result) { x.Dropped, x.Stopped = true, true },
		"stopped":     func(x *Result) { x.Stopped = true },
		"failed":      func(x *Result) { x.Phases[1].Done = false },
	} {
		if s := SummaryOf("S1", "", "da3", t0, t0, v, r(f)); s.State != want {
			t.Errorf("%s: %s", want, s.State)
		}
	}
	// the JSON keel's page reads
	b, _ := json.Marshal(SummaryOf("", "", "da3", t0, t0, v, &Result{}))
	for _, k := range []string{`"disk_then":"da3"`, `"phases":[]`, `"older":0`, `"duration_s":0`, `"state":"failed"`, `"verdict":`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("%s: no %s", b, k)
		}
	}
}

// a running one: the phases so far from its samples, write done once it reads
func TestSummaryOfRunning(t *testing.T) {
	t0 := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	st := State{Running: true, Disk: "da4", Serial: "S4", Size: 1 << 30, Phase: "read", Percent: 75, Started: t0, QueueS: 5, Queued: false,
		Resumes: []disktest.BurnResume{{GapS: 20}},
		Samples: map[string][]disktest.BurnSample{
			"write": {{Dt: 10, Pos: 0.5, MBs: 100, Bytes: 1e9}, {Dt: 10, Pos: 1, MBs: 300, Bytes: 3e9, Stall: true}},
			"read":  {{Dt: 10, Pos: 0.5, MBs: 200, Bytes: 2e9}},
		}}
	s := SummaryOfRunning(st, "M4", t0.Add(time.Hour))
	if s.State != "running" || s.Disk != "da4" || s.DiskThen != "da4" || s.Serial != "S4" || s.Model != "M4" || s.Phase != "read" || s.Percent != 75 ||
		s.DurationS != 3600 || s.GapS != 20 || s.QueueS != 5 || s.Resumes != 1 || s.Verdict != nil {
		t.Errorf("%+v", s)
	}
	if len(s.Phases) != 2 {
		t.Fatalf("phases %+v", s.Phases)
	}
	w, r := s.Phases[0], s.Phases[1]
	if w.Phase != "write" || !w.Done || w.Percent != 100 || w.AvgMBs != 200 || w.Stalls != 1 || w.MinMBs != 100 || w.MaxMBs != 100 || // a stall is not in the spread
		r.Phase != "read" || r.Done || r.Percent != 50 || r.AvgMBs != 200 {
		t.Errorf("write %+v read %+v", w, r)
	}
	// just started: no phase yet, an empty list (not null)
	s = SummaryOfRunning(State{Running: true, Disk: "da4", Queued: true}, "", t0)
	if s.Phases == nil || len(s.Phases) != 0 || !s.Queued {
		t.Errorf("%+v", s)
	}
}
