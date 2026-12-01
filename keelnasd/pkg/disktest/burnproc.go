package disktest

// A burn-in's I/O in a process of its own (keel _burnin). Each raw read or write locks the
// process's memory map to pin its buffer (physio); with 8 disks × 8 streams in keel serve the
// 64 threads fought over that one lock: on a test host six disks reading together
// got 35–42 MB/s each at 30 % busy, the CPUs 85 % in the kernel. One process per disk has its
// own map. The child dies with keel serve (Pdeathsig, and its stdin closing), so a restarted
// keel serve goes on from the saved state alone, never beside an old child.
//
// Protocol: the parent writes one burnReq (JSON) to the child's stdin and keeps stdin open;
// closing it stops the run. The child writes burnEv lines (JSON) to stdout, the hooks in order,
// the last one "result".

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

type burnReq struct {
	Path string      `json:"path"`
	Size int64       `json:"size"`
	Opts BurnOptions `json:"opts"`
}

type burnEv struct {
	Ev     string      `json:"ev"` // phase, bytes, sample, state, phasedone, result
	Phase  string      `json:"phase,omitempty"`
	N      int64       `json:"n,omitempty"` // phase: total; bytes: done
	Sample *BurnSample `json:"sample,omitempty"`
	State  *BurnState  `json:"state,omitempty"`
	Done   *BurnPhase  `json:"done,omitempty"`
	Result *BurnResult `json:"result,omitempty"`
	Err    string      `json:"err,omitempty"`
	// Stopped: the run ended because it was stopped (the parent's context)
	Stopped bool `json:"stopped,omitempty"`
}

// BurnInProc is BurnIn run by "exe _burnin" (exe: keel's own binary, os.Executable).
func BurnInProc(ctx context.Context, exe, path string, size int64, o BurnOptions, h BurnHooks) (BurnResult, error) {
	return burnInCmd(ctx, exec.Command(exe, "_burnin"), path, size, o, h)
}

func burnInCmd(ctx context.Context, cmd *exec.Cmd, path string, size int64, o BurnOptions, h BurnHooks) (BurnResult, error) {
	r := BurnResult{Size: size, Phases: []BurnPhase{}}
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	in, err := cmd.StdinPipe()
	if err != nil {
		return r, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return r, err
	}
	if err := cmd.Start(); err != nil {
		return r, fmt.Errorf("burn-in worker: %w", err)
	}
	if err := json.NewEncoder(in).Encode(burnReq{Path: path, Size: size, Opts: o}); err != nil {
		in.Close()
		cmd.Wait()
		return r, fmt.Errorf("burn-in worker: %w", err)
	}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			in.Close() // the child stops, flushes and reports
		case <-stopped:
		}
	}()
	var res *burnEv
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 256<<20) // a phase's samples come in one line
	for sc.Scan() {
		var e burnEv
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			continue
		}
		switch e.Ev {
		case "phase":
			if h.Phase != nil {
				h.Phase(e.Phase, e.N)
			}
		case "bytes":
			if h.Bytes != nil {
				h.Bytes(e.N)
			}
		case "sample":
			if h.Sample != nil && e.Sample != nil {
				h.Sample(e.Phase, *e.Sample)
			}
		case "state":
			if h.State != nil && e.State != nil {
				h.State(*e.State)
			}
		case "phasedone":
			if h.PhaseDone != nil && e.Done != nil {
				h.PhaseDone(*e.Done)
			}
		case "result":
			res = &e
		}
	}
	io.Copy(io.Discard, out)
	close(stopped)
	in.Close()
	werr := cmd.Wait()
	if res == nil || res.Result == nil {
		if werr == nil {
			werr = errors.New("no result")
		}
		return r, fmt.Errorf("burn-in worker: %w", werr)
	}
	r = *res.Result
	switch {
	case res.Stopped && ctx.Err() != nil:
		return r, ctx.Err()
	case res.Stopped:
		return r, context.Canceled
	case res.Err != "":
		return r, errors.New(res.Err)
	}
	return r, nil
}

// BurnInChild is "keel _burnin": one burnReq from in, the run's events to out. The run stops
// when in reaches its end (the parent closed it, or died).
func BurnInChild(in io.Reader, out io.Writer) error {
	dec := json.NewDecoder(in)
	var q burnReq
	if err := dec.Decode(&q); err != nil {
		return fmt.Errorf("_burnin: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		io.Copy(io.Discard, io.MultiReader(dec.Buffered(), in))
		cancel()
	}()
	var mu sync.Mutex
	enc := json.NewEncoder(out)
	send := func(e burnEv) {
		mu.Lock()
		defer mu.Unlock()
		enc.Encode(e) // the parent gone: nothing to tell
	}
	r, err := BurnIn(ctx, q.Path, q.Size, q.Opts, BurnHooks{
		Phase:     func(ph string, total int64) { send(burnEv{Ev: "phase", Phase: ph, N: total}) },
		Bytes:     func(done int64) { send(burnEv{Ev: "bytes", N: done}) },
		Sample:    func(ph string, s BurnSample) { send(burnEv{Ev: "sample", Phase: ph, Sample: &s}) },
		State:     func(st BurnState) { send(burnEv{Ev: "state", State: &st}) },
		PhaseDone: func(p BurnPhase) { send(burnEv{Ev: "phasedone", Done: &p}) },
	})
	e := burnEv{Ev: "result", Result: &r}
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			e.Stopped = true
		} else {
			e.Err = err.Error()
		}
	}
	send(e)
	return nil
}
