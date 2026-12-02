package burnjob

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"keelnas/pkg/scsifmt"
)

// The format phase (pkg/scsifmt): FORMAT UNIT sent once, its progress asked every
// Env.FormatEvery until the disk is ready, the disk brought back (it has a new name), its serial
// number checked; the write phase follows at once (blocks not written since the format do not
// read). A format cannot be stopped or sent again midway: a stop while it runs is noted, the run
// waits for the disk and ends before writing; after a restart the saved run keeps waiting.

// Formatter formats a disk (scsifmt.Host on a real machine).
type Formatter interface {
	Start(ctx context.Context, st *scsifmt.State) error
	Poll(ctx context.Context, st *scsifmt.State) (ready bool, err error)
	Reattach(ctx context.Context, st *scsifmt.State) (string, error)
}

// formatStall: the format's progress did not move for this long: it is given up (the disk is
// left as it is; it may need to be reseated or formatted again)
var formatStall = time.Hour

// SerialWait, SerialEvery: a disk just back (after its format, two at once) may not answer for
// its serial number yet: an empty answer means "not ready", asked again for up to SerialWait;
// LinkSettle: after the link reset the phy's error counters move for a while: the counters
// "before" are read this long after the disk is back. Variables for the tests (the callers' too).
var (
	SerialWait  = 60 * time.Second
	SerialEvery = 2 * time.Second
	LinkSettle  = 30 * time.Second
)

// serialOf: the serial number disk name gives (e.Serial), asked again while it gives none
func serialOf(ctx context.Context, e Env, name string) string {
	got := e.Serial(name)
	for t := time.Duration(0); got == "" && t < SerialWait; t += SerialEvery {
		if sleepCtx(ctx, SerialEvery) != nil {
			break
		}
		got = e.Serial(name)
	}
	return got
}

// formatPollErrs: answers in a row that were not a progress report before it is given up
const formatPollErrs = 10

// formatPhase runs sv's format (sv.Format, not Done) and gives the disk's name afterwards.
func formatPhase(ctx context.Context, e Env, sv *Saved, l *Live, mu *sync.Mutex, save func()) (string, error) {
	if e.Format == nil {
		return "", errors.New("FORMAT UNIT is not available here")
	}
	every := e.FormatEvery
	if every <= 0 {
		every = 10 * time.Second
	}
	// the format goes on when the run is stopped: the disk would stay detached otherwise
	fctx := context.WithoutCancel(ctx)
	stage := func(s string, total int64) {
		if e.Stage != nil {
			e.Stage(s, total)
		}
	}
	show := func() {
		mu.Lock()
		f := *sv.Format
		mu.Unlock()
		l.mu.Lock()
		l.st.Phase, l.st.Format, l.st.Stopping = "format", &f, ctx.Err() != nil
		if l.fmtT0.IsZero() || f.Percent < l.fmtP0 {
			l.fmtT0, l.fmtP0 = time.Now(), f.Percent
		}
		l.mu.Unlock()
		if e.Bytes != nil {
			e.Bytes(int64(f.Percent * 100))
		}
	}
	stage("format", 10000)
	f := sv.Format
	if f.Issued.IsZero() {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err := e.Format.Start(fctx, f); err != nil {
			return "", err
		}
		mu.Lock()
		f.Issued = e.Now()
		mu.Unlock()
		log.Printf("burn-in: %s (%s): FORMAT UNIT sent (protection type %d)", f.Disk, f.Serial, f.Prot)
		save()
	}
	show()
	lastSave, moved, last, errs := time.Now(), time.Now(), f.Percent, 0
	for {
		ready, err := e.Format.Poll(fctx, f)
		switch {
		case err != nil:
			if errs++; errs >= formatPollErrs {
				return "", err
			}
		case ready:
		default:
			errs = 0
		}
		if f.Percent != last {
			last, moved = f.Percent, time.Now()
		}
		show()
		if ready {
			break
		}
		if time.Since(moved) > formatStall {
			return "", fmt.Errorf("the format made no progress for %s (at %.1f %%)", formatStall, f.Percent)
		}
		if time.Since(lastSave) >= e.StateEvery {
			save()
			lastSave = time.Now()
		}
		if err := sleepCtx(fctx, every); err != nil {
			return "", err
		}
	}
	mu.Lock()
	f.Ready = e.Now()
	mu.Unlock()
	save()
	disk, err := e.Format.Reattach(fctx, f)
	if err != nil {
		save()
		return "", err
	}
	if e.Serial != nil {
		switch got := serialOf(fctx, e, disk); {
		case got == "":
			return "", fmt.Errorf("the disk back after the format, %s, did not give its serial number within %s: not written", disk, SerialWait)
		case got != f.Serial:
			return "", fmt.Errorf("the disk back after the format, %s, says its serial number is %q, not %s", disk, got, f.Serial)
		}
	}
	log.Printf("burn-in: %s: formatted, back as %s (%s)", f.Serial, disk, f.Via)
	mu.Lock()
	f.Done, sv.Disk = true, disk
	mu.Unlock()
	l.mu.Lock()
	l.st.Disk, l.st.Phase, l.st.Stopping = disk, "", false
	ff := *f
	l.st.Format = &ff
	l.mu.Unlock()
	if e.Renamed != nil {
		e.Renamed(disk)
	}
	save()
	return disk, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// FormatHost is the real machine's scsifmt.Host (camcontrol).
func FormatHost() *scsifmt.Host { return &scsifmt.Host{Run: scsifmt.Exec} }
