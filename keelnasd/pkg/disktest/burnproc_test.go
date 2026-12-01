package disktest

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// the test binary is the child when KEEL_BURNIN_CHILD is set
func TestMain(m *testing.M) {
	if os.Getenv("KEEL_BURNIN_CHILD") == "1" {
		if err := BurnInChild(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func childCmd() *exec.Cmd {
	c := exec.Command(os.Args[0], "-test.run=^$")
	c.Env = append(os.Environ(), "KEEL_BURNIN_CHILD=1")
	return c
}

func TestBurnInProc(t *testing.T) {
	size := int64(16 << 20)
	p := burnFile(t, int(size), true)
	var phases, dones []string
	var samples, states int
	r, err := burnInCmd(context.Background(), childCmd(), p, size, BurnOptions{Streams: 4, Block: 1 << 20, Interval: 5 * time.Millisecond, StateEvery: time.Millisecond},
		BurnHooks{Phase: func(ph string, n int64) {
			if n != size {
				t.Errorf("phase %s total %d", ph, n)
			}
			phases = append(phases, ph)
		}, Sample: func(string, BurnSample) { samples++ }, State: func(BurnState) { states++ },
			PhaseDone: func(p BurnPhase) { dones = append(dones, p.Phase) }})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Phases) != 2 || !r.Phases[1].Done || r.Phases[1].NotZero != 0 || r.Streams != 4 {
		t.Fatalf("result %+v", r)
	}
	if len(phases) != 2 || len(dones) != 2 || samples == 0 {
		t.Fatalf("hooks: phases %v dones %v samples %d states %d", phases, dones, samples, states)
	}
	b, _ := os.ReadFile(p)
	for i, c := range b {
		if c != 0 {
			t.Fatalf("byte %d is %#x", i, c)
		}
	}
}

func TestBurnInProcStop(t *testing.T) {
	size := int64(64 << 20)
	p := burnFile(t, int(size), false)
	ctx, cancel := context.WithCancel(context.Background())
	r, err := burnInCmd(ctx, childCmd(), p, size, BurnOptions{Streams: 1, Block: 4096, Interval: time.Millisecond},
		BurnHooks{Bytes: func(int64) { cancel() }, Phase: func(string, int64) { cancel() }})
	if err != context.Canceled || !r.Stopped {
		t.Fatalf("err %v stopped %v", err, r.Stopped)
	}
	if _, err := burnInCmd(context.Background(), childCmd(), p+".gone", size, BurnOptions{}, BurnHooks{}); err == nil {
		t.Fatal("no error for a missing disk")
	}
}
