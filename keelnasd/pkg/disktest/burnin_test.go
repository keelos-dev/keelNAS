package disktest

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"keelnas/pkg/smart"
)

func burnFile(t *testing.T, size int, fill bool) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "disk")
	b := make([]byte, size)
	if fill {
		rand.Read(b)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// zeros over a file full of noise, read back: all zero, both phases to the end
func TestBurnInZeros(t *testing.T) {
	const size = 16<<20 + 3*4096 // not a multiple of the streams' block: the last region is longer
	p := burnFile(t, size, true)
	var phases []string
	var samples int
	r, err := BurnIn(context.Background(), p, size, BurnOptions{Streams: 4, Block: 1 << 20, Interval: 20 * time.Millisecond},
		BurnHooks{Phase: func(ph string, total int64) {
			phases = append(phases, ph)
			if total != size {
				t.Errorf("total %d", total)
			}
		}, Sample: func(string, BurnSample) { samples++ }})
	if err != nil || r.Dropped || r.Stopped || len(r.Phases) != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	b, _ := os.ReadFile(p)
	if !bytes.Equal(b, make([]byte, size)) {
		t.Error("not all zero after the write")
	}
	for _, ph := range r.Phases {
		if !ph.Done || ph.Bytes != size || ph.Errors != 0 || ph.NotZero != 0 || len(ph.Samples) == 0 || ph.AvgMBs <= 0 {
			t.Errorf("%s: %+v", ph.Phase, ph)
		}
		last := ph.Samples[len(ph.Samples)-1]
		if last.Pos != 1 || last.Hi != 1 || last.Lo != 1 {
			t.Errorf("%s: last sample %+v", ph.Phase, last)
		}
	}
	if strings.Join(phases, ",") != "write,read" || samples == 0 {
		t.Errorf("phases %v, %d samples", phases, samples)
	}
	if v := JudgeBurnIn(r, nil, nil); v.Level != OK {
		t.Errorf("verdict %+v", v)
	}
}

// a block that does not read back as zeros is counted, with its first non-zero byte
func TestBurnInNotZero(t *testing.T) {
	const size = 8 << 20
	p := burnFile(t, size, false)
	f, _ := os.OpenFile(p, os.O_RDWR, 0)
	f.WriteAt([]byte{0, 7}, 3<<20+100) // byte 3 MiB + 101
	f.WriteAt([]byte{1}, size-1)
	f.Close()
	r, err := BurnIn(context.Background(), p, size, BurnOptions{Streams: 2, Block: 1 << 20, Only: "read"}, BurnHooks{})
	if err != nil || len(r.Phases) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	ph := r.Phases[0]
	if ph.NotZero != 2 || len(ph.NotZeroAt) != 2 {
		t.Fatalf("%+v", ph)
	}
	got := map[int64]bool{ph.NotZeroAt[0]: true, ph.NotZeroAt[1]: true}
	if !got[3<<20+101] || !got[size-1] {
		t.Errorf("offsets %v", ph.NotZeroAt)
	}
	if v := JudgeBurnIn(r, nil, nil); v.Level != Bad || v.Findings[0].Key != "not_zero" {
		t.Errorf("verdict %+v", v)
	}
}

func TestBurnInCancel(t *testing.T) {
	p := burnFile(t, 4<<20, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := BurnIn(ctx, p, 4<<20, BurnOptions{Block: 1 << 20}, BurnHooks{})
	if !errors.Is(err, context.Canceled) || !r.Stopped || len(r.Phases) != 1 || r.Phases[0].Done {
		t.Errorf("%+v %v", r, err)
	}
	if v := JudgeBurnIn(r, nil, nil); v.Level != Warn || v.Findings[0].Key != "stopped" {
		t.Errorf("verdict %+v", v)
	}
	if _, err := BurnIn(context.Background(), p, 1000, BurnOptions{Block: 1 << 20}, BurnHooks{}); err == nil {
		t.Error("smaller than a block")
	}
	if _, err := BurnIn(context.Background(), p+".gone", 4<<20, BurnOptions{}, BurnHooks{}); err == nil {
		t.Error("no device")
	}
}

// the device node goes away while the run is on (a disk the kernel detached): it stops, "dropped"
func TestBurnInDropped(t *testing.T) {
	const size = 64 << 20
	p := burnFile(t, size, false)
	r, err := BurnIn(context.Background(), p, size, BurnOptions{Streams: 1, Block: 4096, Interval: time.Millisecond},
		BurnHooks{Phase: func(string, int64) { os.Remove(p) }})
	if err != nil || !r.Dropped || len(r.Phases) != 1 || r.Phases[0].Done {
		t.Fatalf("%+v %v", r, err)
	}
	if v := JudgeBurnIn(r, nil, nil); v.Level != Bad || v.Findings[0].Key != "dropped" {
		t.Errorf("verdict %+v", v)
	}
	if !droppedErr(&os.PathError{Op: "write", Path: "/dev/da3", Err: syscall.ENXIO}) || droppedErr(syscall.EIO) {
		t.Error("droppedErr")
	}
}

func TestBurnRegions(t *testing.T) {
	s := burnRegions(10<<20+512, 3, 1<<20)
	if len(s) != 4 || s[0] != 0 || s[1] != 3<<20 || s[2] != 6<<20 || s[3] != 10<<20+512 {
		t.Errorf("%v", s)
	}
}

func TestThinSamples(t *testing.T) {
	var ss []BurnSample
	var bytes, ios int64
	for i := range 1234 {
		s := BurnSample{T: float64(i+1) * 10, Dt: 10, Pos: float64(i+1) / 1234, Bytes: 1e9, IOs: 250, LatMs: 30, MaxMs: float64(i % 7), MBs: 100}
		if i == 600 {
			s = BurnSample{T: s.T, Dt: 10, Pos: s.Pos, Stall: true, MaxMs: 0}
		}
		bytes += s.Bytes
		ios += s.IOs
		ss = append(ss, s)
	}
	th := ThinSamples(ss, 500)
	if len(th) != 500 {
		t.Fatalf("%d samples", len(th))
	}
	var b, n, dt float64
	stalls := 0
	for _, s := range th {
		b += float64(s.Bytes)
		n += float64(s.IOs)
		dt += s.Dt
		if s.Stall {
			stalls++
		}
		if s.MaxMs > 6 || (!s.Stall && (s.MBs < 99.9 || s.MBs > 100.1 || s.LatMs < 29.9 || s.LatMs > 30.1)) {
			t.Errorf("%+v", s)
		}
	}
	if int64(b) != bytes || int64(n) != ios || dt != 12340 || stalls != 1 || th[499].Pos != 1 || th[499].T != 12340 {
		t.Errorf("bytes %v ios %v dt %v stalls %d last %+v", b, n, dt, stalls, th[499])
	}
	if len(ThinSamples(ss[:10], 500)) != 10 {
		t.Error("thinned a short list")
	}
}

func TestBurnStallsSpread(t *testing.T) {
	ss := []BurnSample{{T: 10, Dt: 10, MBs: 200}, {T: 20, Dt: 10, Stall: true}, {T: 30, Dt: 10, Stall: true}, {T: 40, Dt: 10, MBs: 30},
		{T: 50, Dt: 10, MBs: 180}, {T: 60, Dt: 10, Stall: true}, {T: 62, Dt: 2, MBs: 5}}
	st, longest := burnStalls(ss)
	if len(st) != 2 || st[0].T != 10 || st[0].Secs != 20 || st[1].Secs != 10 || longest != 20 {
		t.Errorf("%+v %v", st, longest)
	}
	lo, med, hi := burnSpread(ss, 10*time.Second)
	if lo != 30 || med != 180 || hi != 200 {
		t.Errorf("%v %v %v", lo, med, hi)
	}
}

func p64(v int64) *int64 { return &v }

func TestJudgeBurnIn(t *testing.T) {
	good := func(ph string) BurnPhase {
		return BurnPhase{Phase: ph, Done: true, MinMBs: 150, MedMBs: 200, MaxMBs: 240,
			Samples: []BurnSample{{Dt: 10, MBs: 150}, {Dt: 10, MBs: 200}, {Dt: 10, MBs: 240}}}
	}
	slow := good("write")
	slow.MinMBs = 14 // 7% of the median
	stall := good("read")
	stall.Stalls, stall.LongestS = []BurnStall{{T: 100, Secs: 40}}, 40
	short := good("read")
	short.Stalls, short.LongestS = []BurnStall{{T: 100, Secs: 10}}, 10
	errs := good("read")
	errs.Errors = 3
	for _, c := range []struct {
		name          string
		r             BurnResult
		before, after *SmartCounts
		level         string
		keys          []string
	}{
		{"sound", BurnResult{Phases: []BurnPhase{good("write"), good("read")}}, &SmartCounts{GrownDefects: p64(2)}, &SmartCounts{GrownDefects: p64(2)}, OK, nil},
		{"slow spot", BurnResult{Phases: []BurnPhase{slow, good("read")}}, nil, nil, Warn, []string{"slow_spot"}},
		{"long stall", BurnResult{Phases: []BurnPhase{good("write"), stall}}, nil, nil, Warn, []string{"stall"}},
		{"short stall only", BurnResult{Phases: []BurnPhase{good("write"), short}}, nil, nil, OK, []string{"stall_short"}},
		{"read errors", BurnResult{Phases: []BurnPhase{good("write"), errs}}, nil, nil, Bad, []string{"burn_read_errors"}},
		{"new defects", BurnResult{Phases: []BurnPhase{good("write"), good("read")}},
			&SmartCounts{GrownDefects: p64(0), WriteUncorrected: p64(0), Reallocated: p64(1), MediaErrors: p64(0)},
			&SmartCounts{GrownDefects: p64(5), WriteUncorrected: p64(1), Reallocated: p64(4), MediaErrors: p64(0)}, Bad,
			[]string{"grown_defects", "write_uncorrected", "realloc_grew"}},
		{"dropped", BurnResult{Dropped: true, DropErr: "ENXIO", Phases: []BurnPhase{{Phase: "write"}}}, &SmartCounts{}, nil, Bad, []string{"dropped"}},
	} {
		v := JudgeBurnIn(c.r, c.before, c.after)
		var keys []string
		for _, f := range v.Findings {
			keys = append(keys, f.Key)
		}
		if v.Level != c.level || strings.Join(keys, ",") != strings.Join(c.keys, ",") {
			t.Errorf("%s: %s %v, want %s %v", c.name, v.Level, keys, c.level, c.keys)
		}
	}
}

func TestBurnRefusal(t *testing.T) {
	if err := BurnRefusal(BurnTarget{Name: "da3", Mode: "r0w0e0"}, false); err != nil {
		t.Error(err)
	}
	for _, c := range []struct {
		t    BurnTarget
		usb  bool
		want string
	}{
		{BurnTarget{Name: "da0", Mode: "r2w2e3", Boot: []string{"gpt/keelboot1"}, Pools: []string{"zones"}}, false, "the system itself (gpt/keelboot1); it is in ZFS pool zones"},
		{BurnTarget{Name: "da1", Mounts: []string{"/mnt"}, Swap: true}, false, "mounted on /mnt; it is swap"},
		{BurnTarget{Name: "da2", Guests: []string{"nas1"}}, false, "given to guest nas1"},
		{BurnTarget{Name: "da4", Consumer: "mirror gm0"}, false, "GEOM mirror gm0"},
		{BurnTarget{Name: "da5", Mode: "r1w0e0"}, false, "geom mode r1w0e0"},
		{BurnTarget{Name: "da6", Foreign: `ZFS pool "tank" (id 1, not imported)`}, false, "tank"},
		{BurnTarget{Name: "da7", USB: true}, false, "USB"},
	} {
		err := BurnRefusal(c.t, c.usb)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.t.Name, err, c.want)
		}
	}
	if err := BurnRefusal(BurnTarget{Name: "da7", USB: true}, true); err != nil {
		t.Errorf("USB allowed: %v", err)
	}
	if BurnConfirm("da3", "S1", "S1") != nil || BurnConfirm("da3", "S1", "") == nil || BurnConfirm("da3", "S1", "s1") == nil ||
		BurnConfirm("da3", "S1", "da3") == nil || BurnConfirm("da3", "", "da3") != nil {
		t.Error("confirm")
	}
}

// a run killed mid-write (keel serve gone) goes on from its saved places: everything before
// them is zeros already, everything after is written now, and the read-back finds no other byte
func TestBurnInResumeWrite(t *testing.T) {
	const size = 16 << 20
	p := burnFile(t, size, true)
	ctx, cancel := context.WithCancel(context.Background())
	var st *BurnState
	o := BurnOptions{Streams: 4, Block: 4096, Interval: 5 * time.Millisecond, StateEvery: time.Millisecond}
	BurnIn(ctx, p, size, o, BurnHooks{State: func(s BurnState) {
		if st == nil && s.Phase == "write" && s.Pos[0] > 0 && s.Pos[0] < size/4 {
			st = &s
			cancel()
		}
	}})
	if st == nil {
		t.Fatal("no state saved while writing")
	}
	regions := burnRegions(size, 4, 4096)
	b, _ := os.ReadFile(p)
	for i := range 4 {
		a, e := regions[i], regions[i]+st.Pos[i]
		if !bytes.Equal(b[a:e], make([]byte, e-a)) {
			t.Fatalf("stream %d: not zero before its saved place %d", i, st.Pos[i])
		}
		rand.Read(b[e:regions[i+1]]) // as if nothing after the place was written
	}
	os.WriteFile(p, b, 0o644)
	o.From = &BurnFrom{Phase: "write", Pos: st.Pos, T: st.T}
	o.StateEvery = 0
	var phases []BurnPhase
	r, err := BurnIn(context.Background(), p, size, o, BurnHooks{PhaseDone: func(ph BurnPhase) { phases = append(phases, ph) }})
	if err != nil || len(r.Phases) != 2 || len(phases) != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	w, rd := r.Phases[0], r.Phases[1]
	if !w.Done || w.Bytes != size || !w.Samples[0].Resumed || w.Samples[0].T < st.T || rd.NotZero != 0 || !rd.Done || rd.Samples[0].Resumed {
		t.Errorf("write %+v\nread done %v not zero %d", w.Samples[0], rd.Done, rd.NotZero)
	}
	b, _ = os.ReadFile(p)
	if !bytes.Equal(b, make([]byte, size)) {
		t.Error("not all zero after the resumed write")
	}
	if _, err := BurnIn(context.Background(), p, size, BurnOptions{Streams: 4, Block: 4096, From: &BurnFrom{Phase: "write", Pos: []int64{0}}}, BurnHooks{}); err == nil {
		t.Error("a saved state of other streams went on")
	}
}

// a run killed mid-read goes on reading from its places: a bad block before them is not read
// again, one after them is found
func TestBurnInResumeRead(t *testing.T) {
	const size = 8 << 20
	p := burnFile(t, size, false)
	f, _ := os.OpenFile(p, os.O_RDWR, 0)
	f.WriteAt([]byte{9}, 1000)    // stream 0, already read
	f.WriteAt([]byte{9}, 3<<20+5) // stream 0, not yet
	f.Close()
	r, err := BurnIn(context.Background(), p, size, BurnOptions{Streams: 2, Block: 1 << 20, From: &BurnFrom{Phase: "read", Pos: []int64{2 << 20, 4 << 20}}}, BurnHooks{})
	if err != nil || len(r.Phases) != 1 || r.Phases[0].Phase != "read" {
		t.Fatalf("%+v %v", r, err)
	}
	ph := r.Phases[0]
	if ph.NotZero != 1 || ph.NotZeroAt[0] != 3<<20+5 || ph.Bytes != size || !ph.Done {
		t.Errorf("%+v", ph)
	}
	m := MergePhase(BurnPhase{Phase: "read", Bytes: 6 << 20, Secs: 10, NotZero: 2, NotZeroAt: []int64{1000, 1001}, Samples: []BurnSample{{T: 10, Dt: 10, MBs: 100}}}, ph, time.Second)
	if m.NotZero != 3 || len(m.NotZeroAt) != 3 || m.Secs < 10 || len(m.Samples) != len(ph.Samples)+1 {
		t.Errorf("merged %+v", m)
	}
	pp := BurnPartPhase(BurnState{Phase: "write", Pos: []int64{1 << 20, 2 << 20}, T: 3, Errors: 1}, size, nil, time.Second)
	if pp.Bytes != 3<<20 || pp.Secs != 3 || pp.Errors != 1 || pp.Samples == nil {
		t.Errorf("part %+v", pp)
	}
}

// the read-back's rereads (SAS): a handful is a sound disk, hundreds of thousands a weak one
func TestBurnRereads(t *testing.T) {
	p := func(v int64) *int64 { return &v }
	const size = 1600321314816 // a 1.6T SSD, read whole
	r := BurnResult{Size: size, Phases: []BurnPhase{{Phase: "write", Done: true, Bytes: size, Total: size}, {Phase: "read", Done: true, Bytes: size, Total: size}}}
	for _, c := range []struct {
		a, b int64
		want bool
	}{{1471250, 1471253, false}, {422810, 1325316, true}} {
		ssd := 0
		v := JudgeBurnIn(r, &SmartCounts{ReadRereads: p(c.a), Rotation: &ssd}, &SmartCounts{ReadRereads: p(c.b), Rotation: &ssd})
		got := false
		for _, f := range v.Findings {
			if f.Key == "rereads_grew" {
				got = f.Level == Warn
			}
		}
		if got != c.want {
			t.Errorf("%d → %d: %+v", c.a, c.b, v)
		}
	}
}

// a hard disk's rereads are shown, not judged
func TestBurnRereadsHDD(t *testing.T) {
	p := func(v int64) *int64 { return &v }
	rpm := 7200
	r := BurnResult{Size: 1 << 30, Phases: []BurnPhase{{Phase: "read", Done: true, Bytes: 1 << 30, Total: 1 << 30}}}
	v := JudgeBurnIn(r, &SmartCounts{ReadRereads: p(0), Rotation: &rpm}, &SmartCounts{ReadRereads: p(1e6), Rotation: &rpm})
	for _, f := range v.Findings {
		if f.Key == "rereads_grew" {
			t.Errorf("%+v", v)
		}
	}
}

// every write fails (/dev/full: ENOSPC): the run stops early, and nothing counts as written
func TestBurnInAbortsOnMassFailures(t *testing.T) {
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip("no /dev/full")
	}
	var got []int64
	r, err := BurnIn(context.Background(), "/dev/full", 64<<20, BurnOptions{Streams: 2, Block: 64 << 10, Interval: time.Millisecond},
		BurnHooks{Bytes: func(n int64) { got = append(got, n) }})
	if err != nil {
		t.Fatal(err)
	}
	if r.Aborted == "" || len(r.Phases) != 1 {
		t.Fatalf("%+v", r)
	}
	p := r.Phases[0]
	if p.Bytes != 0 || p.Failed < burnAbortRun*(64<<10) || p.Failed >= 64<<20 || p.Done || p.Errors < int(burnAbortRun) || p.AvgMBs != 0 {
		t.Errorf("bytes %d failed %d errors %d done %v avg %v", p.Bytes, p.Failed, p.Errors, p.Done, p.AvgMBs)
	}
	for _, n := range got {
		if n != 0 {
			t.Fatalf("progress %d from failed writes", n)
		}
	}
	for _, s := range p.Samples {
		if s.Bytes != 0 || s.MBs != 0 {
			t.Errorf("sample %+v", s)
		}
	}
	v := JudgeBurnIn(r, nil, nil)
	if v.Level != Bad || !slices.ContainsFunc(v.Findings, func(f Finding) bool { return f.Key == "aborted" }) {
		t.Errorf("%+v", v)
	}
}

// link errors that grow during the run: the slot is blamed, not the disk
func TestJudgeBurnInLink(t *testing.T) {
	phys := func(inv int64) *SmartCounts {
		return &SmartCounts{Phys: []smart.Phy{{Port: 1, Phy: 0, InvalidDword: inv, LossSync: 19}, {Port: 2, Phy: 1}}}
	}
	r := BurnResult{Phases: []BurnPhase{{Phase: "write", Errors: 95389, Bytes: 0}, {Phase: "read", NotZero: 3}}}
	v := JudgeBurnIn(r, phys(0), phys(12450000))
	if v.Level != Bad {
		t.Fatalf("%+v", v)
	}
	for _, f := range v.Findings {
		switch f.Key {
		case "link_errors":
			if f.Level != Bad || !strings.Contains(f.Text, "invalid DWORD 0 → 12450000") {
				t.Errorf("%+v", f)
			}
		case "write_errors", "not_zero":
			if f.Level != Info {
				t.Errorf("the disk blamed: %+v", f)
			}
		}
	}
	if !slices.ContainsFunc(v.Findings, func(f Finding) bool { return f.Key == "link_errors" }) {
		t.Errorf("no link finding: %+v", v)
	}
	// grown, but every I/O went through at an even speed (a link reset, a noisy slot): a warning
	clean := BurnResult{Phases: []BurnPhase{{Phase: "write", Done: true}, {Phase: "read", Done: true}}}
	v = JudgeBurnIn(clean, phys(459), phys(476))
	if v.Level != Warn || !slices.ContainsFunc(v.Findings, func(f Finding) bool { return f.Key == "link_noisy" }) ||
		slices.ContainsFunc(v.Findings, func(f Finding) bool { return f.Key == "link_errors" }) {
		t.Errorf("clean run: %+v", v)
	}
	// a stall with it: the link is blamed
	stalled := BurnResult{Phases: []BurnPhase{{Phase: "write", Done: true, LongestS: 60}}}
	if v := JudgeBurnIn(stalled, phys(0), phys(500)); v.Level != Bad || !slices.ContainsFunc(v.Findings, func(f Finding) bool { return f.Key == "link_errors" }) {
		t.Errorf("stalled: %+v", v)
	}
	// a few: noted only; the disk's own errors stay bad
	v = JudgeBurnIn(r, phys(0), phys(3))
	if v.Level != Bad || slices.ContainsFunc(v.Findings, func(f Finding) bool { return f.Key == "link_errors" }) ||
		!slices.ContainsFunc(v.Findings, func(f Finding) bool { return f.Key == "link_errors_few" && f.Level == Info }) {
		t.Errorf("%+v", v)
	}
	// none grew (the count from inserting the disk is there before and after)
	if g, _ := LinkGrowth(phys(540000), phys(540000)); g != 0 {
		t.Errorf("%d", g)
	}
}
