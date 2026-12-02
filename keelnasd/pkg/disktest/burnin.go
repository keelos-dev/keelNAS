package disktest

// Burn-in (烧机): the whole disk written with zeros, then read back and every
// byte checked, like Unraid's preclear. DESTRUCTIVE: everything on the disk is gone. What a
// manual run on Sun/SanDisk SAS SSDs (WCE=0, slow at queue depth 1) did, automated:
// Streams workers, each over its own contiguous 1/Streams of the disk, 4 MiB aligned I/O, all
// write first, then all read. Every Interval a sample: bytes, MB/s, the I/Os' average and
// longest latency, and how far the streams are; an interval in which no I/O finished is a
// stall. A read that fails is counted, its block skipped (dd conv=noerror); the disk going away
// (ENXIO, ENOENT, ENODEV, or its device node gone) ends the run: "disk dropped out".
//
// The curves' x axis (Sample.Pos): the fraction of the phase done (bytes of all streams /
// the disk's size), not a disk offset: with N streams in parallel each sample covers N places at
// once. Lo and Hi say where the slowest and the fastest stream are inside their own region
// (0..1): region k is [k/N, (k+1)/N) of the disk, so the sample covered offsets
// k/N + Lo/N .. k/N + Hi/N of each region.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// BurnOptions; the zero value is the defaults.
type BurnOptions struct {
	Streams  int           // parallel workers, each over its own region; default 8
	Block    int           // bytes per I/O; default 4 MiB (a multiple of the sector size)
	Interval time.Duration // between samples; default 10 s
	// Read: only "write", only "read" or both (""); tests use one
	Only string
	// From: go on with a run keel serve did not see to its end (a restart, a reboot): from this
	// phase, each stream from its place (bytes of its region done); the regions must be the
	// same (size, Streams, Block)
	From *BurnFrom
	// StateEvery: how often Hooks.State gets the places that are safe to go on from (0: never)
	StateEvery time.Duration
}

// BurnFrom is where a resumed run goes on.
type BurnFrom struct {
	Phase string  `json:"phase"`
	Pos   []int64 `json:"pos"` // per stream, bytes of its region done
	T     float64 `json:"t"`   // seconds of the phase before (the samples' T go on from it)
}

// BurnState is what a run needs to go on after keel serve is gone: per stream the bytes of its
// region done, counting only I/O that finished (a write phase's after a flush of the disk's
// cache), and the errors so far.
type BurnState struct {
	Phase     string      `json:"phase"`
	Pos       []int64     `json:"pos"`
	T         float64     `json:"t"` // seconds since the phase started (BurnSample.T)
	Errors    int         `json:"errors"`
	ErrAt     []BurnError `json:"error_list,omitempty"`
	NotZero   int64       `json:"not_zero"`
	NotZeroAt []int64     `json:"not_zero_at,omitempty"`
	Map       *BurnMap    `json:"map,omitempty"` // the surface map so far
}

// BurnResume: the run went on after keel serve was restarted (or the host rebooted).
type BurnResume struct {
	At    time.Time `json:"at"`
	Phase string    `json:"phase"`
	Pos   float64   `json:"pos"`   // the phase's fraction done where it went on
	GapS  float64   `json:"gap_s"` // seconds from the last saved state to going on (the run's dead time, up to StateEvery more)
	// Why: "" keel serve restarted; "queue" the host was full and the run waited (keel's queue)
	Why string `json:"why,omitempty"`
}

const (
	defBurnStreams = 8
	// defBurnStreamsHDD: a spinning disk has one head assembly: parallel streams make it seek
	// between their regions (a 4 TB SAS disk read back at 80 MB/s with 8 streams, 2026-11-30)
	defBurnStreamsHDD = 1
	maxBurnStreams    = 64
	defBurnBlock      = 4 << 20
	defBurnInterval   = 10 * time.Second
	burnMaxErrs       = 32 // failed I/Os kept with their offsets (all are counted)
	burnMaxBad        = 16 // offsets of blocks that did not read back as zeros
)

// A phase gives up (BurnResult.Aborted) when its I/Os fail en masse: burnAbortRun failures in a
// row with no I/O that went through between them (all streams together), or once
// burnAbortMin have failed, more than burnAbortFrac of all its I/Os. A broken link or a dead disk
// fails every write; going on for hours only hides it (a run once showed 30 MB/s and went on for
// 3.5 h with every write failing). Variables for the tests.
var (
	burnAbortRun  = int64(256)
	burnAbortMin  = int64(1024)
	burnAbortFrac = 0.5
)

// BurnMap is a phase's surface map (a grid like Hard Disk Sentinel's or
// Victoria's): the disk cut into Cells equal parts in order, each with the slowest I/O in it and
// whether one failed or read back other than zeros. Ms[i]: the slowest I/O's milliseconds + 1,
// 0 for a part not reached (a stopped run); Bad: the parts with a failed I/O or bad data.
type BurnMap struct {
	Cells int      `json:"cells"`
	Ms    []uint32 `json:"ms"`
	Bad   []int    `json:"bad,omitempty"`
}

// BurnMapCells: the parts of a map (fewer on a disk with fewer blocks).
const BurnMapCells = 2048

// MergeMap: a's and b's parts together (the part of a phase before a restart and after it).
func MergeMap(a, b *BurnMap) *BurnMap {
	if a == nil || b == nil || a.Cells != b.Cells || len(a.Ms) != len(b.Ms) {
		if b != nil {
			return b
		}
		return a
	}
	m := &BurnMap{Cells: a.Cells, Ms: slices.Clone(a.Ms)}
	for i, v := range b.Ms {
		m.Ms[i] = max(m.Ms[i], v)
	}
	m.Bad = slices.Clone(a.Bad)
	for _, c := range b.Bad {
		if !slices.Contains(m.Bad, c) {
			m.Bad = append(m.Bad, c)
		}
	}
	slices.Sort(m.Bad)
	return m
}

// BurnSample is one interval of a phase.
type BurnSample struct {
	T     float64 `json:"t"`   // seconds since the phase started, at the interval's end
	Dt    float64 `json:"dt"`  // the interval's length (the last one of a phase is shorter)
	Pos   float64 `json:"pos"` // the fraction of the phase done at its end (0..1): the curves' x
	Lo    float64 `json:"lo"`  // the slowest stream's place in its region (0..1)
	Hi    float64 `json:"hi"`  // the fastest one's
	Bytes int64   `json:"b"`   // bytes done in the interval
	MBs   float64 `json:"mbs"` // MB/s (10^6 bytes) over the interval
	IOs   int64   `json:"n"`   // I/Os finished in it
	LatMs float64 `json:"lat"` // their average latency
	MaxMs float64 `json:"max"` // the longest one
	Stall bool    `json:"stall,omitempty"`
	// Resumed: the first sample after the run went on (keel serve restarted); T and Pos jump
	Resumed bool `json:"resumed,omitempty"`
}

// BurnStall: intervals one after the other in which no I/O finished.
type BurnStall struct {
	T    float64 `json:"t"`   // seconds since the phase started, when it began
	Secs float64 `json:"s"`   // how long
	Pos  float64 `json:"pos"` // where the phase was (Sample.Pos)
}

// BurnError is one failed I/O.
type BurnError struct {
	Off int64  `json:"off"`
	Err string `json:"err"`
}

// BurnPhase is what one phase ("write", "read") saw.
type BurnPhase struct {
	Phase string `json:"phase"`
	Bytes int64  `json:"bytes"` // done (failed blocks not: a failed write wrote nothing)
	// Failed: bytes of the blocks whose I/O failed (skipped, like dd conv=noerror)
	Failed int64   `json:"failed_bytes,omitempty"`
	Total  int64   `json:"total"`
	Secs   float64 `json:"secs"`
	AvgMBs float64 `json:"avg_mbs"`
	// over the full intervals that were not stalls, before thinning
	MinMBs float64     `json:"min_mbs"`
	MedMBs float64     `json:"median_mbs"`
	MaxMBs float64     `json:"max_mbs"`
	Errors int         `json:"errors"`
	ErrAt  []BurnError `json:"error_list,omitempty"`
	// NotZero: blocks that read back with a byte other than zero; NotZeroAt the first few's
	// first such byte
	NotZero   int64        `json:"not_zero"`
	NotZeroAt []int64      `json:"not_zero_at,omitempty"`
	Stalls    []BurnStall  `json:"stalls,omitempty"`
	LongestS  float64      `json:"longest_stall_s,omitempty"`
	Samples   []BurnSample `json:"samples"`
	Map       *BurnMap     `json:"map,omitempty"`
	Done      bool         `json:"done"` // went to the end (not stopped, the disk did not drop)
}

// BurnResult is the run.
type BurnResult struct {
	Size    int64       `json:"size"`
	Streams int         `json:"streams"`
	Block   int         `json:"block"`
	Phases  []BurnPhase `json:"phases"`
	Dropped bool        `json:"dropped,omitempty"` // the disk went away
	DropErr string      `json:"drop_error,omitempty"`
	Stopped bool        `json:"stopped,omitempty"` // cancelled (the stop button)
	// Aborted: the run gave up by itself: nearly every I/O failed (burnAbort), the disk or its
	// link is not fit to be tested further
	Aborted string `json:"aborted,omitempty"`
	// Resumes: keel serve restarted and the run went on (each time)
	Resumes []BurnResume `json:"resumes,omitempty"`
	// QueueS: seconds the run waited in keel's queue (the host was full), before it started and
	// while paused
	QueueS float64 `json:"queue_s,omitempty"`
	// Interrupted: keel serve restarted and the run could not go on: why (the disk is gone, in
	// use); where: InterruptPhase at InterruptPos
	Interrupted    string  `json:"interrupted,omitempty"`
	InterruptPhase string  `json:"interrupt_phase,omitempty"`
	InterruptPos   float64 `json:"interrupt_pos,omitempty"`
}

// BurnHooks follow a run; any may be nil. Phase: a phase starts (total bytes); Bytes: done in
// the phase so far (about every Interval/10); Sample: each sample as it is taken.
// State: the places to go on from (every StateEvery; may come late, after the phase ended);
// PhaseDone: a phase ended (a write phase's after its flush).
type BurnHooks struct {
	Phase     func(phase string, total int64)
	Bytes     func(done int64)
	Sample    func(phase string, s BurnSample)
	State     func(BurnState)
	PhaseDone func(BurnPhase)
}

// droppedErr: the error says the device is gone (a disk detached by the kernel answers ENXIO).
func droppedErr(err error) bool {
	return errors.Is(err, errNXIO) || errors.Is(err, os.ErrNotExist) || errors.Is(err, errNODEV)
}

// BurnIn writes zeros over the disk at path (its raw device, /dev/da3) of size bytes and reads
// them back. The error is for a run that could not start (or ctx's when stopped); a run that
// ended because the disk dropped returns a result with Dropped and no error.
func BurnIn(ctx context.Context, path string, size int64, o BurnOptions, h BurnHooks) (BurnResult, error) {
	if o.Streams <= 0 {
		o.Streams = defBurnStreams
	}
	o.Streams = min(o.Streams, maxBurnStreams)
	if o.Block <= 0 {
		o.Block = defBurnBlock
	}
	if o.Interval <= 0 {
		o.Interval = defBurnInterval
	}
	r := BurnResult{Size: size, Streams: o.Streams, Block: o.Block, Phases: []BurnPhase{}}
	if size < int64(o.Block) {
		return r, fmt.Errorf("%s: %d bytes, too small", path, size)
	}
	// fewer streams on a small disk: each gets at least one block
	o.Streams = int(min(int64(o.Streams), size/int64(o.Block)))
	r.Streams = o.Streams
	if o.From != nil {
		if len(o.From.Pos) != o.Streams || (o.From.Phase != "write" && o.From.Phase != "read") {
			return r, fmt.Errorf("%s: cannot go on: %d streams saved, %d now, phase %q", path, len(o.From.Pos), o.Streams, o.From.Phase)
		}
		regions := burnRegions(size, o.Streams, o.Block)
		for i, p := range o.From.Pos {
			if p < 0 || p > regions[i+1]-regions[i] {
				return r, fmt.Errorf("%s: cannot go on: stream %d at %d, its region is %d bytes", path, i, p, regions[i+1]-regions[i])
			}
		}
	}
	flag := os.O_RDWR
	if o.Only == "read" || (o.From != nil && o.From.Phase == "read") {
		flag = os.O_RDONLY
	}
	f, err := os.OpenFile(path, flag, 0)
	if err != nil {
		return r, err
	}
	defer f.Close()
	for _, ph := range []string{"write", "read"} {
		if (o.Only != "" && o.Only != ph) || (o.From != nil && o.From.Phase == "read" && ph == "write") {
			continue
		}
		p, dropped, aborted := burnPhase(ctx, f, path, size, o, ph, h)
		r.Phases = append(r.Phases, p)
		if dropped != nil {
			r.Dropped, r.DropErr = true, dropped.Error()
			return r, nil
		}
		if aborted != "" {
			r.Aborted = aborted
			return r, nil
		}
		if ctx.Err() != nil {
			r.Stopped = true
			return r, ctx.Err()
		}
		if ph == "write" {
			if err := f.Sync(); err != nil && droppedErr(err) {
				r.Dropped, r.DropErr = true, err.Error()
				return r, nil
			}
		}
		if h.PhaseDone != nil {
			h.PhaseDone(p)
		}
	}
	return r, nil
}

// regions: stream i covers [start[i], start[i+1]); block-aligned, the last takes the rest.
func burnRegions(size int64, streams, block int) []int64 {
	per := size / int64(streams) / int64(block) * int64(block)
	s := make([]int64, streams+1)
	for i := range streams {
		s[i] = int64(i) * per
	}
	s[streams] = size
	return s
}

func burnPhase(ctx context.Context, f *os.File, path string, size int64, o BurnOptions, phase string, h BurnHooks) (BurnPhase, error, string) {
	p := BurnPhase{Phase: phase, Total: size, Samples: []BurnSample{}}
	if h.Phase != nil {
		h.Phase(phase, size)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	write := phase == "write"
	regions := burnRegions(size, o.Streams, o.Block)
	start := make([]int64, o.Streams) // bytes of each region done before (a resumed run)
	t00 := 0.0
	var from int64
	if o.From != nil && o.From.Phase == phase {
		copy(start, o.From.Pos)
		t00 = o.From.T
		for _, v := range start {
			from += v
		}
	}
	var (
		done, ios, latNs, maxNs atomic.Int64
		// failed: bytes of failed I/Os; fails, oks: I/Os failed and gone through in the phase;
		// failRun: failures since the last one that went through
		failed, fails, oks, failRun atomic.Int64
		pos                         = make([]atomic.Int64, o.Streams) // bytes done in each region
		mu                          sync.Mutex
		dropped                     error
		aborted                     string
		closed                      bool // the phase returned: a worker still hanging in a detached disk's I/O must not touch p
	)
	cells := int(min(int64(BurnMapCells), max(1, (size+int64(o.Block)-1)/int64(o.Block))))
	cellMs := make([]atomic.Uint32, cells)
	bad := map[int]bool{} // under mu
	cellOf := func(off int64) int { return int(min(int64(cells-1), off/((size+int64(cells)-1)/int64(cells)))) }
	mapOf := func() *BurnMap { // mu held
		m := &BurnMap{Cells: cells, Ms: make([]uint32, cells)}
		for i := range cellMs {
			m.Ms[i] = cellMs[i].Load()
		}
		for c := range bad {
			m.Bad = append(m.Bad, c)
		}
		slices.Sort(m.Bad)
		return m
	}
	fail := func(off int64, err error) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		if droppedErr(err) {
			if dropped == nil {
				dropped = err
			}
			stop()
			return
		}
		p.Errors++
		bad[cellOf(off)] = true
		if len(p.ErrAt) < burnMaxErrs {
			p.ErrAt = append(p.ErrAt, BurnError{Off: off, Err: err.Error()})
		}
		n, run := fails.Add(1), failRun.Add(1)
		if aborted == "" && (run >= burnAbortRun || (n >= burnAbortMin && float64(n) > burnAbortFrac*float64(n+oks.Load()))) {
			aborted = fmt.Sprintf("%s: %d of %d I/Os failed (%d in a row): stopped early", phase, n, n+oks.Load(), run)
			stop()
		}
	}
	zero := make([]byte, o.Block)
	done.Store(from)
	for i := range start {
		pos[i].Store(start[i])
	}
	var wg sync.WaitGroup
	for i := range o.Streams {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			buf := alignedBuf(o.Block)
			defer freeBuf(buf)
			if write {
				clear(buf) // anonymous memory is zero already; a plain make() is too
			}
			for off := regions[i] + start[i]; off < regions[i+1] && ctx.Err() == nil; {
				n := int(min(int64(o.Block), regions[i+1]-off))
				t0 := time.Now()
				var err error
				var got int
				if write {
					got, err = f.WriteAt(buf[:n], off)
				} else {
					got, err = f.ReadAt(buf[:n], off)
					if errors.Is(err, io.EOF) && got == n {
						err = nil
					}
				}
				lat := time.Since(t0).Nanoseconds()
				if err == nil && got < n {
					err = io.ErrShortWrite
					if !write {
						err = io.ErrUnexpectedEOF
					}
				}
				if err != nil {
					fail(off, err)
				} else {
					oks.Add(1)
					failRun.Store(0)
				}
				if err == nil && !write && !bytes.Equal(buf[:n], zero[:n]) {
					at := off
					for j, c := range buf[:n] {
						if c != 0 {
							at = off + int64(j)
							break
						}
					}
					mu.Lock()
					if closed {
						mu.Unlock()
						return
					}
					p.NotZero++
					bad[cellOf(off)] = true
					if len(p.NotZeroAt) < burnMaxBad {
						p.NotZeroAt = append(p.NotZeroAt, at)
					}
					mu.Unlock()
				}
				c, ms := &cellMs[cellOf(off)], uint32(min(lat/1e6+1, 1<<31))
				for v := c.Load(); ms > v && !c.CompareAndSwap(v, ms); v = c.Load() {
				}
				ios.Add(1)
				latNs.Add(lat)
				for m := maxNs.Load(); lat > m && !maxNs.CompareAndSwap(m, lat); m = maxNs.Load() {
				}
				off += int64(n)
				if err != nil { // a failed block is skipped: tried, not written or read
					failed.Add(int64(n))
				} else {
					done.Add(int64(n))
				}
				pos[i].Store(off - regions[i])
			}
		}(i)
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	t0 := time.Now()
	last, lastDone := t0, from
	resumed := o.From != nil && o.From.Phase == phase
	sample := func(now time.Time) {
		dt := now.Sub(last).Seconds()
		d := done.Load()
		n, l, mx := ios.Swap(0), latNs.Swap(0), maxNs.Swap(0)
		s := BurnSample{T: t00 + now.Sub(t0).Seconds(), Dt: dt, Resumed: resumed, Pos: float64(d+failed.Load()) / float64(size), Bytes: d - lastDone, IOs: n, MaxMs: float64(mx) / 1e6}
		if dt > 0 {
			s.MBs = float64(s.Bytes) / dt / 1e6
		}
		if n > 0 {
			s.LatMs = float64(l) / float64(n) / 1e6
		}
		s.Lo, s.Hi = 1, 0
		for i := range o.Streams {
			if rs := regions[i+1] - regions[i]; rs > 0 {
				x := float64(pos[i].Load()) / float64(rs)
				s.Lo, s.Hi = min(s.Lo, x), max(s.Hi, x)
			}
		}
		s.Stall = n == 0 && dt >= o.Interval.Seconds()/2 // the short last one is no stall
		resumed = false
		p.Samples = append(p.Samples, s)
		if h.Sample != nil {
			h.Sample(phase, s)
		}
		last, lastDone = now, d
	}
	// the state to go on from: the places first, then (writing) a flush of the disk's cache, so
	// that everything before them is on the disk; in its own goroutine (a flush may hang in a
	// failing disk like any I/O), one at a time
	var stateBusy atomic.Bool
	lastState := t0
	state := func(now time.Time) {
		if h.State == nil || o.StateEvery <= 0 || now.Sub(lastState) < o.StateEvery || !stateBusy.CompareAndSwap(false, true) {
			return
		}
		lastState = now
		st := BurnState{Phase: phase, Pos: make([]int64, o.Streams), T: t00 + now.Sub(t0).Seconds()}
		for i := range pos {
			st.Pos[i] = pos[i].Load()
		}
		mu.Lock()
		st.Errors, st.ErrAt, st.NotZero, st.NotZeroAt = p.Errors, slices.Clone(p.ErrAt), p.NotZero, slices.Clone(p.NotZeroAt)
		st.Map = mapOf()
		mu.Unlock()
		go func() {
			defer stateBusy.Store(false)
			if write && f.Sync() != nil {
				return
			}
			h.State(st)
		}()
	}
	tick := time.NewTicker(max(o.Interval/10, time.Millisecond))
	defer tick.Stop()
	for waiting := true; waiting; {
		select {
		case <-finished:
			waiting = false
		case now := <-tick.C:
			if h.Bytes != nil {
				h.Bytes(done.Load())
			}
			state(now)
			if now.Sub(last) >= o.Interval {
				sample(now)
				// a disk the kernel detached: its node goes, an I/O hanging in it may never return
				if _, err := os.Stat(path); err != nil && droppedErr(err) {
					mu.Lock()
					if dropped == nil {
						dropped = err
					}
					mu.Unlock()
					stop()
					waiting = false
				}
			}
		}
	}
	now := time.Now()
	if now.Sub(last) > o.Interval/20 || len(p.Samples) == 0 {
		sample(now)
	}
	if h.Bytes != nil {
		h.Bytes(done.Load())
	}
	p.Bytes, p.Failed = done.Load(), failed.Load()
	p.Secs = now.Sub(t0).Seconds() // this run's part only (MergePhase adds the earlier one)
	if p.Secs > 0 {
		p.AvgMBs = float64(p.Bytes-from) / p.Secs / 1e6
	}
	mu.Lock()
	err, ab := dropped, aborted
	closed = true
	defer mu.Unlock() // p is copied out under it: a hanging worker may still finish an I/O later
	p.Done = err == nil && ab == "" && ctx.Err() == nil && p.Bytes+p.Failed == size
	p.Map = mapOf()
	p.MinMBs, p.MedMBs, p.MaxMBs = burnSpread(p.Samples, o.Interval)
	p.Stalls, p.LongestS = burnStalls(p.Samples)
	return p, err, ab
}

// burnSpread: min, median and max MB/s over the intervals at least half an Interval long that
// were not stalls (those are counted on their own)
func burnSpread(ss []BurnSample, interval time.Duration) (lo, med, hi float64) {
	var v []float64
	for _, s := range ss {
		if !s.Stall && s.Dt >= interval.Seconds()/2 {
			v = append(v, s.MBs)
		}
	}
	if len(v) == 0 {
		for _, s := range ss { // a phase shorter than an interval: its one sample
			if !s.Stall {
				v = append(v, s.MBs)
			}
		}
	}
	if len(v) == 0 {
		return 0, 0, 0
	}
	slices.Sort(v)
	return v[0], v[len(v)/2], v[len(v)-1]
}

// burnStalls merges stall samples that follow each other.
func burnStalls(ss []BurnSample) ([]BurnStall, float64) {
	var out []BurnStall
	longest := 0.0
	in := false
	for _, s := range ss {
		if !s.Stall {
			in = false
			continue
		}
		if !in {
			out = append(out, BurnStall{T: s.T - s.Dt, Pos: s.Pos})
			in = true
		}
		out[len(out)-1].Secs += s.Dt
		longest = max(longest, out[len(out)-1].Secs)
	}
	return out, longest
}

// ThinSamples merges neighbouring samples so that at most n are left (a run of hours has
// thousands): bytes, I/Os and time add up, MB/s and the average latency follow from them, the
// longest latency is the longest, a merged sample is a stall when one of its parts was.
func ThinSamples(ss []BurnSample, n int) []BurnSample {
	if n <= 0 || len(ss) <= n {
		return ss
	}
	out := make([]BurnSample, 0, n)
	for k := range n {
		a, b := k*len(ss)/n, (k+1)*len(ss)/n
		g := ss[a:b]
		m := BurnSample{T: g[len(g)-1].T, Pos: g[len(g)-1].Pos, Lo: g[0].Lo, Hi: g[len(g)-1].Hi}
		var lat float64
		for _, s := range g {
			m.Dt += s.Dt
			m.Bytes += s.Bytes
			m.IOs += s.IOs
			lat += s.LatMs * float64(s.IOs)
			m.MaxMs = max(m.MaxMs, s.MaxMs)
			m.Stall = m.Stall || s.Stall
		}
		if m.Dt > 0 {
			m.MBs = float64(m.Bytes) / m.Dt / 1e6
		}
		if m.IOs > 0 {
			m.LatMs = lat / float64(m.IOs)
		}
		out = append(out, m)
	}
	return out
}

// MergePhase joins the part of a phase before a restart (a, from the saved state) and the part
// after it (b, its Bytes counting a's too): times, errors and samples add up, the speeds and
// stalls are worked out again over all samples.
func MergePhase(a, b BurnPhase, interval time.Duration) BurnPhase {
	m := b
	m.Secs = a.Secs + b.Secs
	if m.Secs > 0 {
		m.AvgMBs = float64(m.Bytes) / m.Secs / 1e6
	}
	m.Errors = a.Errors + b.Errors
	m.ErrAt = append(slices.Clone(a.ErrAt), b.ErrAt...)
	if len(m.ErrAt) > burnMaxErrs {
		m.ErrAt = m.ErrAt[:burnMaxErrs]
	}
	m.NotZero = a.NotZero + b.NotZero
	m.NotZeroAt = append(slices.Clone(a.NotZeroAt), b.NotZeroAt...)
	if len(m.NotZeroAt) > burnMaxBad {
		m.NotZeroAt = m.NotZeroAt[:burnMaxBad]
	}
	m.Samples = append(slices.Clone(a.Samples), b.Samples...)
	m.Map = MergeMap(a.Map, b.Map)
	m.MinMBs, m.MedMBs, m.MaxMBs = burnSpread(m.Samples, interval)
	m.Stalls, m.LongestS = burnStalls(m.Samples)
	return m
}

// BurnPartPhase is a phase as far as a saved state goes (for MergePhase, or a run that could
// not go on): its samples, the errors of the state, the bytes its places add up to.
func BurnPartPhase(st BurnState, size int64, samples []BurnSample, interval time.Duration) BurnPhase {
	p := BurnPhase{Phase: st.Phase, Total: size, Secs: st.T, Errors: st.Errors, ErrAt: st.ErrAt, NotZero: st.NotZero, NotZeroAt: st.NotZeroAt, Samples: samples, Map: st.Map}
	for _, v := range st.Pos {
		p.Bytes += v
	}
	if p.Secs > 0 {
		p.AvgMBs = float64(p.Bytes) / p.Secs / 1e6
	}
	if p.Samples == nil {
		p.Samples = []BurnSample{}
	}
	p.MinMBs, p.MedMBs, p.MaxMBs = burnSpread(p.Samples, interval)
	p.Stalls, p.LongestS = burnStalls(p.Samples)
	return p
}

// SpreadOf: min, median and max MB/s over samples (a running phase's, for an overview), the
// interval taken as the longest sample's
func SpreadOf(ss []BurnSample) (lo, med, hi float64) {
	var iv float64
	for _, s := range ss {
		iv = max(iv, s.Dt)
	}
	return burnSpread(ss, time.Duration(iv*float64(time.Second)))
}

// DefaultBurnStreams is the number of parallel streams for a disk when none is asked for: 8 for
// an SSD (a SAS SSD with its write cache off is slow with one queue), 1 for a spinning disk
// (sequential: parallel streams only make its heads seek).
func DefaultBurnStreams(ssd bool) int {
	if ssd {
		return defBurnStreams
	}
	return defBurnStreamsHDD
}
