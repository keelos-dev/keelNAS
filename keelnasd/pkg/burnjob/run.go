// Package burnjob runs a burn-in (pkg/disktest's zero write and read back) as a job that
// outlives its process: saved while it runs (Store), resumed from there, queued while the
// machine is full (gate.go), and shown while it runs (Live). keelOS's host and keelNAS run their
// disks' burn-ins with it; what each one refuses, how it keeps the results and its job list
// stay theirs.
package burnjob

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"sync"
	"time"

	"keelnas/pkg/disktest"
	"keelnas/pkg/scsifmt"
)

// SamplesKeep: samples per phase a result and a status keep (ThinSamples).
const SamplesKeep = 500

// readGuess: bytes/s, a read-back's speed before it started (rough, for the ETA)
const readGuess = 400e6

// Result is a finished (or stopped) run: disktest's result and the error counters before and
// after.
type Result struct {
	disktest.BurnResult
	Before *disktest.SmartCounts `json:"smart_before,omitempty"`
	After  *disktest.SmartCounts `json:"smart_after,omitempty"`
	// Format: the run began with FORMAT UNIT (how it went); FormatErr: why it did not go through
	Format    *scsifmt.State `json:"format,omitempty"`
	FormatErr string         `json:"format_error,omitempty"`
	// BeforeFormat: the counters before the format, for information (Before is read after the
	// disk came back and its link settled: the link reset counts on the phy)
	BeforeFormat *disktest.SmartCounts `json:"smart_before_format,omitempty"`
}

// Wrote: the run changed the disk (a phase began, or FORMAT UNIT was sent): its result is kept
// even when it was stopped, the disk's data is gone.
func (r Result) Wrote() bool {
	return len(r.Phases) > 0 || (r.Format != nil && !r.Format.Issued.IsZero())
}

// Judge is the run's verdict: disktest.JudgeBurnIn, and a FORMAT UNIT that failed.
func Judge(r Result) disktest.Verdict {
	v := disktest.JudgeBurnIn(r.BurnResult, r.Before, r.After)
	if r.FormatErr != "" {
		v.Findings = append(v.Findings, disktest.Finding{Level: disktest.Bad, Key: "format_failed", Args: []any{r.FormatErr}, Text: "FORMAT UNIT did not go through: " + r.FormatErr})
		v.Level = disktest.Bad
	}
	return v
}

// State is a running burn-in as shown (GET …/burnin while it runs).
type State struct {
	Running bool      `json:"running"`
	Disk    string    `json:"disk,omitempty"`
	Serial  string    `json:"serial,omitempty"`
	Model   string    `json:"model,omitempty"`
	Started time.Time `json:"started,omitzero"`
	Streams int       `json:"streams,omitempty"`
	Size    int64     `json:"size,omitempty"`
	Phase   string    `json:"phase,omitempty"` // format, write, read
	// Format: the run's FORMAT UNIT (nil: none); Stopping: stopped while the disk formats: the
	// format cannot be stopped, the run ends when the disk is back
	Format   *scsifmt.State `json:"format,omitempty"`
	Stopping bool           `json:"stopping,omitempty"`
	// Percent: of the whole run (write and read), PhasePercent of the phase; ETAS: seconds left
	// (rough: the phase's speed so far, the read guessed at least as fast as readGuess)
	Percent      float64                          `json:"percent"`
	PhasePercent float64                          `json:"phase_percent"`
	ETAS         int64                            `json:"eta_s,omitempty"`
	MBs          float64                          `json:"mbs"` // the newest sample's
	Samples      map[string][]disktest.BurnSample `json:"samples,omitempty"`
	// Maps: each phase's surface map so far (the running one's as of its last saved state)
	Maps   map[string]*disktest.BurnMap `json:"maps,omitempty"`
	Before *disktest.SmartCounts        `json:"smart_before,omitempty"`
	// Resumes: the service restarted while it ran and it went on
	Resumes []disktest.BurnResume `json:"resumes,omitempty"`
	// Queued: it waits in the queue (the machine is full, or the one before it is being
	// measured); QueueS: seconds it waited so far (now included)
	Queued   bool      `json:"queued,omitempty"`
	QueueS   float64   `json:"queue_s,omitempty"`
	queuedAt time.Time // the wait now
}

// Live is one run as it goes.
type Live struct {
	mu   sync.Mutex
	st   State
	done int64 // in the phase (a resumed one: from bytes before)
	from int64
	t0   time.Time
	// the format's progress when it was first seen by this process and when (its ETA)
	fmtT0 time.Time
	fmtP0 float64
}

// NewSaved: a new run's saved state.
func NewSaved(key, disk, serial, model string, size int64, streams, block int, allowUSB bool, now time.Time) *Saved {
	return &Saved{Key: key, Disk: disk, Serial: serial, Model: model, Size: size, Streams: streams, Block: block, AllowUSB: allowUSB, Started: now}
}

// NewLive: what disk's run (sv; a resumed one has its samples so far) shows from the start.
func NewLive(disk string, sv *Saved, now time.Time) *Live {
	l := &Live{st: State{Running: true, Disk: disk, Serial: sv.Serial, Model: sv.Model, Started: now, Streams: sv.Streams, Size: sv.Size,
		Samples: map[string][]disktest.BurnSample{}}}
	if sv.Format != nil {
		f := *sv.Format
		l.st.Format = &f
		if !f.Done {
			l.st.Phase = "format"
		}
	}
	if !sv.Saved.IsZero() {
		l.st.Started, l.st.Before = sv.Started, sv.Before
		l.st.Maps = map[string]*disktest.BurnMap{}
		for _, p := range sv.Done {
			l.st.Samples[p.Phase] = slices.Clone(p.Samples)
			l.st.Maps[p.Phase] = p.Map
		}
		if sv.Cur != nil {
			l.st.Samples[sv.Cur.Phase] = slices.Clone(sv.CurSamples)
			l.st.Maps[sv.Cur.Phase] = sv.Cur.Map
		}
	}
	return l
}

// Disk: the disk's name.
func (l *Live) Disk() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st.Disk
}

// Status: the run now, samples thinned to SamplesKeep per phase.
func (l *Live) Status(now time.Time) State {
	l.mu.Lock()
	st := l.st
	if st.Queued {
		st.QueueS += now.Sub(st.queuedAt).Seconds()
	}
	st.Samples = map[string][]disktest.BurnSample{}
	for k, v := range l.st.Samples {
		st.Samples[k] = disktest.ThinSamples(slices.Clone(v), SamplesKeep)
	}
	st.Maps = maps.Clone(l.st.Maps) // the hooks change l's
	if l.st.Format != nil {
		f := *l.st.Format
		st.Format = &f
	}
	done, from, t0, fmtT0, fmtP0 := l.done, l.from, l.t0, l.fmtT0, l.fmtP0
	l.mu.Unlock()
	// the phases of the run, each an equal part of Percent: format (when asked), write, read
	n, i := 2.0, 0.0
	if st.Format != nil {
		n, i = 3, 1
	}
	if st.Phase == "read" {
		i++
	}
	switch {
	case st.Phase == "format" && st.Format != nil:
		st.PhasePercent = st.Format.Percent
		st.Percent = st.PhasePercent / n
		if secs := now.Sub(fmtT0).Seconds(); st.Format.Percent > fmtP0 && secs > 0 {
			left := (100 - st.Format.Percent) / ((st.Format.Percent - fmtP0) / secs)
			st.ETAS = int64(left + float64(st.Size)/writeGuess + float64(st.Size)/readGuess)
		}
	case st.Size > 0:
		st.PhasePercent = 100 * float64(done) / float64(st.Size)
		st.Percent = (100*i + st.PhasePercent) / n
		if secs := time.Since(t0).Seconds(); done > from && secs > 0 {
			rate := float64(done-from) / secs // a resumed phase: since it went on
			left := float64(st.Size-done) / rate
			if st.Phase == "write" {
				left += float64(st.Size) / max(rate, readGuess)
			}
			st.ETAS = int64(left)
		}
	}
	return st
}

// writeGuess: bytes/s, a write's speed before it started (rough, for the ETA while formatting)
const writeGuess = 150e6

// Env is what Run needs of its caller.
type Env struct {
	Now func() time.Time
	// Smart: the disk's error counters (nil: none)
	Smart func(name string) *disktest.SmartCounts
	// Burn: disktest.BurnIn, normally in a process of its own (disktest.BurnInProc)
	Burn func(ctx context.Context, path string, size int64, o disktest.BurnOptions, h disktest.BurnHooks) (disktest.BurnResult, error)
	Dev  func(name string) string // the disk's device node
	// Save keeps the run's state (Store.Save)
	Save func(sv Saved, now time.Time)
	// Interval: disktest's sample interval; StateEvery: how often the state is saved
	Interval, StateEvery time.Duration
	// Stage, Bytes: the job's stage ("queued", write, read) and bytes done in it; may be nil
	Stage func(stage string, total int64)
	Bytes func(n int64)
	// Format: runs a saved run's FORMAT UNIT (Saved.Format; nil: such a run fails); FormatEvery:
	// how often its progress is asked (default 10 s)
	Format      Formatter
	FormatEvery time.Duration
	// Renamed: the disk has another name now (it came back after the format as a new daN)
	Renamed func(name string)
	// Serial: the serial number the disk called name says it has now, checked against the run's
	// before anything is written ("" cannot tell: not checked); nil: not checked
	Serial func(name string) string
}

// Run runs disk name's burn-in sv (a new one, or a saved one to go on with) until it ends or
// ctx does, waiting in the queue whenever it must. The result has every phase, the parts from
// before a restart or a pause joined in, samples thinned to SamplesKeep. err: Burn's error, or
// ctx's when stopped while queued. The caller drops sv from its Store afterwards.
func Run(ctx context.Context, e Env, name string, sv *Saved, l *Live) (Result, error) {
	resumed := !sv.Saved.IsZero()
	b := Result{}
	o := disktest.BurnOptions{Streams: sv.Streams, Block: sv.Block, Interval: e.Interval, StateEvery: e.StateEvery}
	stage := func(s string, total int64) {
		if e.Stage != nil {
			e.Stage(s, total)
		}
	}
	// a resumed run: pre is the running phase's part from before (its errors and samples so far:
	// the saved state counts all parts), next the phase to go on with ("": none left)
	var pre *disktest.BurnPhase
	next := "write"
	// where: the phase to go on with and its part so far, from the saved state (the service
	// restarted, or the queue paused the run)
	where := func() {
		pre, next, o.From = nil, "write", nil
		switch {
		case sv.Cur != nil:
			p := disktest.BurnPartPhase(*sv.Cur, sv.Size, slices.Clone(sv.CurSamples), e.Interval)
			pre, next = &p, sv.Cur.Phase
			o.From = &disktest.BurnFrom{Phase: next, Pos: sv.Cur.Pos, T: sv.Cur.T}
		case len(sv.Done) == 1:
			next = "read"
			o.From = &disktest.BurnFrom{Phase: "read", Pos: make([]int64, sv.Streams)}
		case len(sv.Done) >= 2:
			next = ""
		}
	}
	// goesOn records that the run goes on (why: "" after a restart, "queue" after the queue
	// paused it) since gone
	goesOn := func(why string, since time.Time) {
		if next == "" {
			return
		}
		at := 0.0
		if pre != nil {
			at = float64(pre.Bytes) / float64(max(sv.Size, 1))
		}
		sv.Resumes = append(sv.Resumes, disktest.BurnResume{At: e.Now(), Phase: next, Pos: at, GapS: e.Now().Sub(since).Seconds(), Why: why})
		l.mu.Lock()
		l.st.Resumes = slices.Clone(sv.Resumes)
		l.mu.Unlock()
	}
	var mu sync.Mutex // guards sv
	save := func() {
		mu.Lock()
		cp := *sv
		cp.Done, cp.CurSamples = slices.Clone(sv.Done), slices.Clone(sv.CurSamples)
		if sv.Format != nil {
			f := *sv.Format
			cp.Format = &f
		}
		mu.Unlock()
		e.Save(cp, e.Now())
	}
	formatting := sv.Format != nil && !sv.Format.Done
	if resumed {
		b.Before = sv.Before
		where()
		if !formatting {
			goesOn("", sv.Saved)
		}
	}
	if formatting {
		if resumed {
			sv.Resumes = append(sv.Resumes, disktest.BurnResume{At: e.Now(), Phase: "format", Pos: sv.Format.Percent / 100, GapS: e.Now().Sub(sv.Saved).Seconds()})
			l.mu.Lock()
			l.st.Resumes = slices.Clone(sv.Resumes)
			l.mu.Unlock()
		}
		if sv.Format.Issued.IsZero() && sv.BeforeFormat == nil {
			sv.BeforeFormat = e.Smart(name)
		}
		b.BeforeFormat = sv.BeforeFormat
		save() // in the file before FORMAT UNIT is sent: a restart waits for the disk again
		nm, ferr := formatPhase(ctx, e, sv, l, &mu, save)
		f := *sv.Format
		b.Format = &f
		if ferr != nil || ctx.Err() != nil {
			if ferr != nil {
				b.FormatErr = ferr.Error()
				log.Printf("burn-in: %s (%s): FORMAT UNIT: %v", name, sv.Serial, ferr)
			}
			b.BurnResult = disktest.BurnResult{Size: sv.Size, Streams: sv.Streams, Block: sv.Block, Phases: []disktest.BurnPhase{}, Resumes: sv.Resumes,
				Stopped: ctx.Err() != nil}
			if ferr == nil {
				ferr = ctx.Err()
			}
			return b, ferr
		}
		name = nm
	} else if sv.Format != nil {
		f := *sv.Format
		b.Format = &f
		b.BeforeFormat = sv.BeforeFormat
	}
	// the counters before; after a format they are read right before writing (below), when the
	// link reset is LinkSettle behind
	needBefore := sv.Before == nil && len(sv.Done) == 0 && sv.Cur == nil && sv.Format != nil
	if sv.Before == nil && len(sv.Done) == 0 && sv.Cur == nil && sv.Format == nil {
		b.Before = e.Smart(name)
		sv.Before = b.Before
		l.mu.Lock()
		l.st.Before = b.Before
		l.mu.Unlock()
	}
	if !resumed || formatting {
		save() // a run waiting in the queue is in the file too: a reboot does not drop it
	}
	var res disktest.BurnResult
	var err error
	g := burnGateJoin(name)
	defer g.leave()
	var pausedAt time.Time
	for next != "" {
		stage("queued", sv.Size)
		l.mu.Lock()
		q0 := e.Now()
		l.st.Queued, l.st.queuedAt = true, q0
		if pre != nil { // where it stands while it waits (a resumed or paused run)
			l.st.Phase, l.done, l.from, l.t0 = pre.Phase, pre.Bytes, pre.Bytes, time.Now()
		} else if next == "read" {
			l.st.Phase, l.done, l.from, l.t0 = "read", 0, 0, time.Now()
		}
		l.mu.Unlock()
		err = g.wait(ctx)
		mu.Lock()
		sv.QueueS += e.Now().Sub(q0).Seconds()
		mu.Unlock()
		l.mu.Lock()
		l.st.Queued, l.st.QueueS = false, sv.QueueS
		l.mu.Unlock()
		if err != nil { // stopped while it waited
			res = disktest.BurnResult{Stopped: true}
			break
		}
		if !pausedAt.IsZero() {
			goesOn("queue", pausedAt)
			save()
		}
		// the disk's serial number right before anything is written: names move when disks come
		// and go, the run follows the disk, not its name
		if e.Serial != nil && sv.Serial != "" {
			if got := serialOf(ctx, e, name); got != sv.Serial {
				err = fmt.Errorf("%s says its serial number is %q, not %s: not written", name, got, sv.Serial)
				res = disktest.BurnResult{}
				break
			}
		}
		if needBefore {
			if since := e.Now().Sub(sv.Format.Ready); since < LinkSettle {
				sleepCtx(ctx, LinkSettle-since)
			}
			needBefore = false
			mu.Lock()
			b.Before = e.Smart(name)
			sv.Before = b.Before
			mu.Unlock()
			l.mu.Lock()
			l.st.Before = b.Before
			l.mu.Unlock()
			save()
		}
		rctx, pause := context.WithCancel(ctx)
		g.running(pause)
		res, err = e.Burn(rctx, e.Dev(name), sv.Size, o, disktest.BurnHooks{
			Phase: func(ph string, total int64) {
				g.phase()
				stage(ph, total)
				var from int64
				if o.From != nil && o.From.Phase == ph {
					for _, v := range o.From.Pos {
						from += v
					}
				}
				l.mu.Lock()
				l.st.Phase, l.done, l.from, l.t0 = ph, from, from, time.Now()
				l.mu.Unlock()
				mu.Lock()
				if sv.Cur == nil || sv.Cur.Phase != ph {
					sv.Cur, sv.CurSamples = &disktest.BurnState{Phase: ph, Pos: make([]int64, sv.Streams)}, nil
				}
				mu.Unlock()
				save()
			},
			Bytes: func(done int64) {
				if e.Bytes != nil {
					e.Bytes(done)
				}
				l.mu.Lock()
				l.done = done
				l.mu.Unlock()
			},
			Sample: func(ph string, s disktest.BurnSample) {
				g.sample(ph, s.MBs)
				l.mu.Lock()
				l.st.Samples[ph] = append(l.st.Samples[ph], s)
				l.st.MBs = s.MBs
				l.mu.Unlock()
				mu.Lock()
				if sv.Cur != nil && sv.Cur.Phase == ph {
					sv.CurSamples = append(sv.CurSamples, s)
				}
				mu.Unlock()
			},
			State: func(st disktest.BurnState) {
				if pre != nil && pre.Phase == st.Phase { // the saved state counts the part before too
					st.Errors += pre.Errors
					st.ErrAt = append(slices.Clone(pre.ErrAt), st.ErrAt...)
					st.NotZero += pre.NotZero
					st.NotZeroAt = append(slices.Clone(pre.NotZeroAt), st.NotZeroAt...)
					st.Map = disktest.MergeMap(pre.Map, st.Map)
				}
				l.mu.Lock()
				if l.st.Maps == nil {
					l.st.Maps = map[string]*disktest.BurnMap{}
				}
				l.st.Maps[st.Phase] = st.Map
				l.mu.Unlock()
				mu.Lock()
				ok := sv.Cur != nil && sv.Cur.Phase == st.Phase // late, after its phase ended: dropped
				if ok {
					sv.Cur = &st
				}
				mu.Unlock()
				if ok {
					save()
				}
			},
			PhaseDone: func(p disktest.BurnPhase) {
				if pre != nil && pre.Phase == p.Phase {
					p = disktest.MergePhase(*pre, p, e.Interval)
				}
				p.Samples = disktest.ThinSamples(p.Samples, stateSamples)
				l.mu.Lock()
				if l.st.Maps == nil {
					l.st.Maps = map[string]*disktest.BurnMap{}
				}
				l.st.Maps[p.Phase] = p.Map
				l.mu.Unlock()
				mu.Lock()
				sv.Done = append(slices.DeleteFunc(sv.Done, func(q disktest.BurnPhase) bool { return q.Phase == p.Phase }), p)
				sv.Cur, sv.CurSamples = nil, nil
				mu.Unlock()
				save()
			},
		})
		pause()
		if ctx.Err() != nil || !g.wasPaused() {
			break
		}
		// paused by the queue: from the saved state again (its part before is in sv)
		log.Printf("burn-in: %s paused, the machine is full; it goes on when another run ends", name)
		pausedAt = e.Now()
		where()
		res = disktest.BurnResult{}
	}
	// the result: the phases that ended (joined with their parts from before a restart), then
	// the one that did not end, joined the same way
	mu.Lock()
	phases := slices.Clone(sv.Done)
	mu.Unlock()
	ended := func(ph string) bool {
		return slices.ContainsFunc(phases, func(q disktest.BurnPhase) bool { return q.Phase == ph })
	}
	for _, p := range res.Phases {
		if ended(p.Phase) {
			continue
		}
		if pre != nil && pre.Phase == p.Phase {
			p = disktest.MergePhase(*pre, p, e.Interval)
		}
		phases = append(phases, p)
	}
	if pre != nil && !ended(pre.Phase) && !slices.ContainsFunc(phases, func(q disktest.BurnPhase) bool { return q.Phase == pre.Phase }) {
		phases = append(phases, *pre) // it could not start again
	}
	if phases == nil {
		phases = []disktest.BurnPhase{}
	}
	res.Phases, res.Size, res.Streams, res.Block, res.Resumes, res.QueueS = phases, sv.Size, sv.Streams, sv.Block, sv.Resumes, sv.QueueS
	b.BurnResult = res
	if !res.Dropped {
		b.After = e.Smart(name)
	}
	for i := range b.Phases {
		b.Phases[i].Samples = disktest.ThinSamples(b.Phases[i].Samples, SamplesKeep)
	}
	return b, err
}

// Interrupted is the result of a saved run that cannot go on (why), as of when it was saved.
func Interrupted(sv Saved, why string, interval time.Duration) Result {
	r := disktest.BurnResult{Size: sv.Size, Streams: sv.Streams, Block: sv.Block, Phases: slices.Clone(sv.Done), Resumes: sv.Resumes, QueueS: sv.QueueS, Interrupted: why}
	switch {
	case sv.Cur != nil:
		p := disktest.BurnPartPhase(*sv.Cur, sv.Size, sv.CurSamples, interval)
		r.Phases = append(r.Phases, p)
		r.InterruptPhase, r.InterruptPos = p.Phase, float64(p.Bytes)/float64(max(sv.Size, 1))
	case len(sv.Done) == 1:
		r.InterruptPhase = "read"
	default:
		r.InterruptPhase = "write"
	}
	if r.Phases == nil {
		r.Phases = []disktest.BurnPhase{}
	}
	for i := range r.Phases {
		r.Phases[i].Samples = disktest.ThinSamples(r.Phases[i].Samples, SamplesKeep)
	}
	res := Result{BurnResult: r, Before: sv.Before, BeforeFormat: sv.BeforeFormat}
	if sv.Format != nil {
		f := *sv.Format
		res.Format = &f
	}
	return res
}
