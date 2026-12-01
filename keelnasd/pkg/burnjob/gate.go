package burnjob

// The burn-in queue: burn-ins run side by side only while the host keeps up with all of
// them, so that each disk's curve is the disk's and not the host's. It does not guess the host's limit (the
// controller, its link, an expander, the CPUs): it measures it. A run is let in one at a time;
// after it is let in, or after a running one goes from writing to reading (reads are about
// twice as fast), the others' speed over burnGateWindow (after burnGateSettle to settle) is
// compared with theirs over the burnGateWindow before. When it fell below burnGateDrop of it
// the host is full: the run let in last is paused (its child stopped; it goes on from its saved
// places, at most Env.StateEvery redone) and goes back to the front of the queue, and nothing
// is let in until a run ends. A queued run holds its disk (no other test starts on it).

import (
	"context"
	"log"
	"slices"
	"sync"
	"time"
)

var (
	burnGateSettle = 20 * time.Second
	burnGateWindow = 60 * time.Second
	burnGateEvery  = 5 * time.Second
	burnGateDrop   = 0.85
	burnGateNow    = time.Now
)

// burnGateRun is one burn-in in the queue or running.
type burnGateRun struct {
	name   string
	ready  chan struct{} // closed when let in
	pause  func()        // stops the running child
	paused bool          // the gate paused it: it waits at the front again
	since  time.Time     // let in
	rates  []burnRate    // its samples since it was let in
}

type burnRate struct {
	t   time.Time
	ph  string
	mbs float64
}

// burnEvent: a run let in, or one that went on to its next phase; checked once at
// t + settle + window.
type burnEvent struct {
	t       time.Time
	who     *burnGateRun
	checked bool
}

var burnGate struct {
	sync.Mutex
	queue, active []*burnGateRun
	ev            *burnEvent
	full          bool
	ticking       bool
}

func burnGateJoin(name string) *burnGateRun { return &burnGateRun{name: name} }

// wait queues r (at the front when the gate paused it) until it is let in, or ctx ends.
func (r *burnGateRun) wait(ctx context.Context) error {
	g := &burnGate
	g.Lock()
	r.ready = make(chan struct{})
	if r.paused {
		g.queue = slices.Insert(g.queue, 0, r)
	} else {
		g.queue = append(g.queue, r)
	}
	r.paused, r.pause = false, nil
	burnGateTick(burnGateNow())
	if !g.ticking {
		g.ticking = true
		go burnGateLoop()
	}
	g.Unlock()
	select {
	case <-r.ready:
		return nil
	case <-ctx.Done():
		g.Lock()
		g.queue = slices.DeleteFunc(g.queue, func(q *burnGateRun) bool { return q == r })
		g.active = slices.DeleteFunc(g.active, func(q *burnGateRun) bool { return q == r }) // let in just now
		g.Unlock()
		return ctx.Err()
	}
}

// running: r's child runs; stop pauses it.
func (r *burnGateRun) running(stop func()) {
	burnGate.Lock()
	r.pause = stop
	burnGate.Unlock()
}

// wasPaused: the gate stopped r's child.
func (r *burnGateRun) wasPaused() bool {
	burnGate.Lock()
	defer burnGate.Unlock()
	return r.paused
}

// phase: r went on to a phase (its first one included).
func (r *burnGateRun) phase() {
	g := &burnGate
	g.Lock()
	defer g.Unlock()
	if slices.Contains(g.active, r) {
		g.ev = &burnEvent{t: burnGateNow(), who: r}
	}
}

// sample: one of r's samples.
func (r *burnGateRun) sample(ph string, mbs float64) {
	g := &burnGate
	g.Lock()
	defer g.Unlock()
	now := burnGateNow()
	r.rates = append(r.rates, burnRate{t: now, ph: ph, mbs: mbs})
	keep := 2*burnGateWindow + burnGateSettle + time.Minute
	r.rates = slices.DeleteFunc(r.rates, func(x burnRate) bool { return now.Sub(x.t) > keep })
}

// leave: r ended; the host has room again.
func (r *burnGateRun) leave() {
	g := &burnGate
	g.Lock()
	defer g.Unlock()
	g.queue = slices.DeleteFunc(g.queue, func(q *burnGateRun) bool { return q == r })
	was := len(g.active)
	g.active = slices.DeleteFunc(g.active, func(q *burnGateRun) bool { return q == r })
	if len(g.active) != was {
		g.full = false
	}
	if g.ev != nil && g.ev.who == r {
		g.ev = nil
	}
	burnGateTick(burnGateNow())
}

func burnGateLoop() {
	for {
		g := &burnGate
		g.Lock()
		every := burnGateEvery // the tests change it
		g.Unlock()
		time.Sleep(every)
		g.Lock()
		if len(g.queue) == 0 && len(g.active) == 0 {
			g.ticking, g.ev, g.full = false, nil, false
			g.Unlock()
			return
		}
		burnGateTick(burnGateNow())
		g.Unlock()
	}
}

// burnGateTick (burnGate locked): checks the last event when its time came, lets the next run
// in when the host is not full and nothing is being checked.
func burnGateTick(now time.Time) {
	g := &burnGate
	if e := g.ev; e != nil && !e.checked && now.Sub(e.t) >= burnGateSettle+burnGateWindow {
		e.checked = true
		if before, after, ok := burnGateCompare(e, g.active); ok && after < burnGateDrop*before && len(g.active) > 1 {
			g.full = true
			n := g.active[0]
			for _, a := range g.active {
				if a.since.After(n.since) {
					n = a
				}
			}
			log.Printf("burn-in: the host is full (the others' speed %.0f → %.0f MB/s): %s waits until a run ends", before, after, n.name)
			n.paused = true
			g.active = slices.DeleteFunc(g.active, func(q *burnGateRun) bool { return q == n })
			if n.pause != nil {
				n.pause()
			}
		}
	}
	if !g.full && len(g.queue) > 0 && (g.ev == nil || g.ev.checked) {
		r := g.queue[0]
		g.queue = g.queue[1:]
		r.since, r.rates = now, nil
		g.active = append(g.active, r)
		g.ev = &burnEvent{t: now, who: r}
		close(r.ready)
	}
}

// burnGateCompare: the other running runs' speed (the sum of their means) in the window before
// e and in the window after it settled; only runs that stayed in one phase over both count.
func burnGateCompare(e *burnEvent, active []*burnGateRun) (before, after float64, ok bool) {
	mean := func(rs []burnRate, from, to time.Time, ph string) (float64, string, bool) {
		var s float64
		n := 0
		for _, x := range rs {
			if x.t.After(from) && !x.t.After(to) {
				if ph == "" {
					ph = x.ph
				}
				if x.ph != ph {
					return 0, "", false
				}
				s += x.mbs
				n++
			}
		}
		if n < 3 {
			return 0, "", false
		}
		return s / float64(n), ph, true
	}
	for _, o := range active {
		if o == e.who {
			continue
		}
		b, ph, ok1 := mean(o.rates, e.t.Add(-burnGateWindow), e.t, "")
		if !ok1 {
			continue
		}
		a, _, ok2 := mean(o.rates, e.t.Add(burnGateSettle), e.t.Add(burnGateSettle+burnGateWindow), ph)
		if !ok2 {
			continue
		}
		before, after, ok = before+b, after+a, true
	}
	return before, after, ok
}
