package burnjob

import (
	"context"
	"testing"
	"time"
)

func TestBurnGate(t *testing.T) {
	t0 := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	now := t0
	burnGate.Lock()
	oldNow, oldEvery := burnGateNow, burnGateEvery
	burnGateNow, burnGateEvery = func() time.Time { return now }, time.Hour
	burnGate.Unlock()
	defer func() {
		burnGate.Lock()
		burnGateNow, burnGateEvery = oldNow, oldEvery
		burnGate.Unlock()
	}()
	tick := func(d time.Duration) {
		burnGate.Lock()
		now = now.Add(d)
		burnGateTick(now)
		burnGate.Unlock()
	}
	let := func(r *burnGateRun) chan error {
		c := make(chan error, 1)
		go func() { c <- r.wait(context.Background()) }()
		for {
			burnGate.Lock()
			in := r.ready != nil
			burnGate.Unlock()
			if in {
				return c
			}
			time.Sleep(time.Millisecond)
		}
	}
	in := func(c chan error) bool {
		select {
		case <-c:
			return true
		case <-time.After(20 * time.Millisecond):
			return false
		}
	}
	// a runs alone; b waits for a's first measurement, then comes in
	a, b, c := burnGateJoin("a"), burnGateJoin("b"), burnGateJoin("c")
	if !in(let(a)) {
		t.Fatal("a not let in")
	}
	a.running(func() {})
	cb := let(b)
	for range 8 {
		tick(10 * time.Second)
		a.sample("write", 200)
	}
	if !in(cb) {
		t.Fatal("b not let in after a's measurement")
	}
	paused := false
	b.running(func() { paused = true })
	cc := let(c)
	// a slows down to 120 MB/s with b: the host is full, b is paused, c waits
	for range 9 {
		tick(10 * time.Second)
		a.sample("write", 120)
		b.sample("write", 120)
	}
	if !paused || !b.wasPaused() || in(cc) {
		t.Fatalf("paused %v, c in", paused)
	}
	cb = let(b) // b at the front again
	tick(10 * time.Second)
	if in(cb) || in(cc) {
		t.Fatal("let in while full")
	}
	a.leave() // room again: b first
	if !in(cb) || in(cc) {
		t.Fatal("b not first after a ended")
	}
	b.leave()
	c.leave()
	burnGate.Lock()
	n := len(burnGate.queue) + len(burnGate.active)
	burnGate.Unlock()
	if n != 0 {
		t.Fatalf("%d left", n)
	}
}
