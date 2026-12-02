package burnjob

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"keelnas/pkg/disktest"
	"keelnas/pkg/scsifmt"
)

// fakeFormat: progress 0 → 50 → 100 over polls, then the disk comes back as da6
type fakeFormat struct {
	mu      sync.Mutex
	started int
	polls   int
	back    string
	err     error // Reattach's
}

func (f *fakeFormat) Start(_ context.Context, st *scsifmt.State) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started++
	return nil
}

func (f *fakeFormat) Poll(_ context.Context, st *scsifmt.State) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	st.Percent = min(100, float64(f.polls-1)*50)
	return st.Percent >= 100, nil
}

func (f *fakeFormat) Reattach(_ context.Context, st *scsifmt.State) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	st.Disk, st.Via = f.back, "phy"
	return f.back, nil
}

type runRec struct {
	mu      sync.Mutex
	saves   []Saved
	renamed []string
	devs    []string
	stages  []string
	smartAt []string // the name the counters were read by
}

func formatEnv(t *testing.T, f Formatter, rec *runRec, serials map[string]string) Env {
	oW, oE, oS := SerialWait, SerialEvery, LinkSettle
	t.Cleanup(func() { SerialWait, SerialEvery, LinkSettle = oW, oE, oS })
	SerialWait, SerialEvery, LinkSettle = 50*time.Millisecond, time.Millisecond, time.Millisecond
	return Env{Now: time.Now, Interval: time.Millisecond, StateEvery: time.Millisecond, FormatEvery: time.Millisecond, Format: f,
		Smart: func(name string) *disktest.SmartCounts {
			rec.mu.Lock()
			rec.smartAt = append(rec.smartAt, name)
			rec.mu.Unlock()
			return &disktest.SmartCounts{Health: "passed"}
		},
		Dev:  func(name string) string { return "/dev/" + name },
		Save: func(sv Saved, now time.Time) { rec.mu.Lock(); rec.saves = append(rec.saves, sv); rec.mu.Unlock() },
		Burn: func(ctx context.Context, path string, size int64, o disktest.BurnOptions, h disktest.BurnHooks) (disktest.BurnResult, error) {
			rec.mu.Lock()
			rec.devs = append(rec.devs, path)
			rec.mu.Unlock()
			r := disktest.BurnResult{Size: size}
			for _, ph := range []string{"write", "read"} {
				h.Phase(ph, size)
				p := disktest.BurnPhase{Phase: ph, Bytes: size, Total: size, Done: true}
				h.PhaseDone(p)
				r.Phases = append(r.Phases, p)
			}
			return r, nil
		},
		Stage:   func(s string, _ int64) { rec.mu.Lock(); rec.stages = append(rec.stages, s); rec.mu.Unlock() },
		Renamed: func(n string) { rec.mu.Lock(); rec.renamed = append(rec.renamed, n); rec.mu.Unlock() },
		Serial:  func(name string) string { return serials[name] },
	}
}

// the phases in order: format (sent once, polled to 100 %), the disk back under a new name with
// its serial number checked, the counters read after the format, write and read on the new name
func TestRunFormatPhase(t *testing.T) {
	f := &fakeFormat{back: "da6"}
	rec := &runRec{}
	e := formatEnv(t, f, rec, map[string]string{"da6": "S4", "da4": "OTHER"})
	sv := NewSaved("S4", "da4", "S4", "M", 8<<20, 2, 1<<20, false, time.Now())
	sv.Format = &scsifmt.State{Serial: "S4", Disk: "da4", Pass: "pass10", Prot: 2}
	l := NewLive("da4", sv, time.Now())
	if st := l.Status(time.Now()); st.Phase != "format" || st.Format == nil {
		t.Fatalf("%+v", st)
	}
	b, err := Run(context.Background(), e, "da4", sv, l)
	if err != nil {
		t.Fatal(err)
	}
	if f.started != 1 || f.polls != 3 {
		t.Errorf("started %d polls %d", f.started, f.polls)
	}
	if b.Format == nil || !b.Format.Done || b.Format.Issued.IsZero() || b.Format.Ready.IsZero() || b.Format.Disk != "da6" || b.FormatErr != "" {
		t.Errorf("format %+v %q", b.Format, b.FormatErr)
	}
	if !slices.Equal(rec.renamed, []string{"da6"}) || !slices.Equal(rec.devs, []string{"/dev/da6"}) || sv.Disk != "da6" {
		t.Errorf("renamed %v devs %v disk %s", rec.renamed, rec.devs, sv.Disk)
	}
	// once before the format (for information), the "before" after the disk is back on its new name
	if len(rec.smartAt) != 3 || rec.smartAt[0] != "da4" || rec.smartAt[1] != "da6" || b.BeforeFormat == nil || b.Before == nil {
		t.Errorf("counters read on %v", rec.smartAt)
	}
	if i := slices.Index(rec.stages, "format"); i < 0 || i > slices.Index(rec.stages, "write") {
		t.Errorf("stages %v", rec.stages)
	}
	// FORMAT UNIT is in the file before it is sent, and as sent before the disk is back
	if len(rec.saves) < 3 || rec.saves[0].Format == nil || !rec.saves[0].Format.Issued.IsZero() {
		t.Errorf("first save %+v", rec.saves[0].Format)
	}
	if !slices.ContainsFunc(rec.saves, func(s Saved) bool { return s.Format != nil && !s.Format.Issued.IsZero() && !s.Format.Done }) {
		t.Error("never saved while formatting")
	}
	if len(b.Phases) != 2 || !b.Wrote() || Judge(b).Level != disktest.OK {
		t.Errorf("%+v %+v", b.Phases, Judge(b))
	}
}

// a restart while it formats: FORMAT UNIT is not sent again, the run keeps waiting for the disk
func TestRunFormatResumed(t *testing.T) {
	f := &fakeFormat{back: "da7"}
	rec := &runRec{}
	e := formatEnv(t, f, rec, map[string]string{"da7": "S4"})
	sv := NewSaved("S4", "da4", "S4", "M", 8<<20, 2, 1<<20, false, time.Now().Add(-time.Hour))
	sv.Format = &scsifmt.State{Serial: "S4", Disk: "da4", Pass: "pass10", Issued: time.Now().Add(-time.Hour), Percent: 30}
	sv.Saved = time.Now().Add(-time.Minute)
	l := NewLive("da4", sv, time.Now())
	b, err := Run(context.Background(), e, "da4", sv, l)
	if err != nil {
		t.Fatal(err)
	}
	if f.started != 0 || !b.Format.Done || !slices.Equal(rec.devs, []string{"/dev/da7"}) {
		t.Errorf("started %d %+v %v", f.started, b.Format, rec.devs)
	}
	if len(b.Resumes) != 1 || b.Resumes[0].Phase != "format" || b.Resumes[0].Pos != 0.3 {
		t.Errorf("%+v", b.Resumes)
	}
}

// the disk does not come back, or another disk answers in its place: nothing is written, the
// verdict says the format failed, the run is kept (the disk's data is gone)
func TestRunFormatFails(t *testing.T) {
	for _, c := range []struct {
		f    *fakeFormat
		want string
	}{
		{&fakeFormat{err: errors.New("the disk S4 did not come back")}, "did not come back"},
		{&fakeFormat{back: "da6"}, "not S4"},
	} {
		rec := &runRec{}
		e := formatEnv(t, c.f, rec, map[string]string{"da6": "OTHER"})
		sv := NewSaved("S4", "da4", "S4", "M", 8<<20, 2, 1<<20, false, time.Now())
		sv.Format = &scsifmt.State{Serial: "S4", Disk: "da4", Pass: "pass10"}
		b, err := Run(context.Background(), e, "da4", sv, NewLive("da4", sv, time.Now()))
		if err == nil || !strings.Contains(b.FormatErr, c.want) || len(rec.devs) != 0 || !b.Wrote() {
			t.Errorf("%v %q %v", err, b.FormatErr, rec.devs)
		}
		if v := Judge(b); v.Level != disktest.Bad || !slices.ContainsFunc(v.Findings, func(x disktest.Finding) bool { return x.Key == "format_failed" }) {
			t.Errorf("%+v", v)
		}
	}
}

// the serial number is checked right before writing: a disk that took the name is not written
func TestRunSerialChecked(t *testing.T) {
	rec := &runRec{}
	e := formatEnv(t, nil, rec, map[string]string{"da4": "OTHER"})
	sv := NewSaved("S4", "da4", "S4", "M", 8<<20, 2, 1<<20, false, time.Now())
	b, err := Run(context.Background(), e, "da4", sv, NewLive("da4", sv, time.Now()))
	if err == nil || !strings.Contains(err.Error(), "not S4") || len(rec.devs) != 0 || b.Wrote() {
		t.Errorf("%v %v %+v", err, rec.devs, b.Phases)
	}
	// a new run is saved before it waits in the queue (a reboot does not drop a queued run)
	if len(rec.saves) == 0 || rec.saves[0].Cur != nil || len(rec.saves[0].Done) != 0 {
		t.Errorf("saves %+v", rec.saves)
	}
}

// two disks back at once: the new periph answers with no serial number at first (not ready);
// that is waited out, only another serial number is a mismatch, and one that never comes fails
func TestRunFormatSerialNotReady(t *testing.T) {
	for _, c := range []struct {
		empty int // empty answers before the right one (-1: never)
		ok    bool
	}{{3, true}, {-1, false}} {
		f := &fakeFormat{back: "da1"}
		rec := &runRec{}
		e := formatEnv(t, f, rec, nil)
		var n int
		var mu sync.Mutex
		e.Serial = func(name string) string {
			mu.Lock()
			defer mu.Unlock()
			if n++; c.empty < 0 || n <= c.empty {
				return ""
			}
			return "S3"
		}
		sv := NewSaved("S3", "da3", "S3", "M", 8<<20, 2, 1<<20, false, time.Now())
		sv.Format = &scsifmt.State{Serial: "S3", Disk: "da3", Pass: "pass3"}
		b, err := Run(context.Background(), e, "da3", sv, NewLive("da3", sv, time.Now()))
		if c.ok && (err != nil || !slices.Equal(rec.devs, []string{"/dev/da1"})) {
			t.Errorf("%d empty: %v %v", c.empty, err, rec.devs)
		}
		if !c.ok && (err == nil || !strings.Contains(b.FormatErr, "did not give its serial number") || len(rec.devs) != 0) {
			t.Errorf("never: %v %q %v", err, b.FormatErr, rec.devs)
		}
	}
}
