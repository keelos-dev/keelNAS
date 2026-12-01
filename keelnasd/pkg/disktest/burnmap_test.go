package disktest

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"
)

func TestBurnMap(t *testing.T) {
	size := int64(8 << 20)
	p := burnFile(t, int(size), true)
	r, err := BurnIn(context.Background(), p, size, BurnOptions{Streams: 2, Block: 64 << 10, Interval: time.Millisecond}, BurnHooks{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ph := range r.Phases {
		m := ph.Map
		if m == nil || m.Cells != 128 || len(m.Ms) != 128 || len(m.Bad) != 0 || slices.Contains(m.Ms, 0) {
			t.Fatalf("%s: map %+v", ph.Phase, m)
		}
	}
	// a block that does not read back as zeros: its part is bad
	b, _ := os.ReadFile(p)
	b[5<<20+7] = 1
	os.WriteFile(p, b, 0o644)
	r, _ = BurnIn(context.Background(), p, size, BurnOptions{Streams: 2, Block: 64 << 10, Only: "read"}, BurnHooks{})
	if m := r.Phases[0].Map; m == nil || !slices.Equal(m.Bad, []int{80}) {
		t.Fatalf("bad parts: %+v", m)
	}
	// merged: the slower of both, bad parts of both
	a := &BurnMap{Cells: 3, Ms: []uint32{5, 0, 0}, Bad: []int{0}}
	c := &BurnMap{Cells: 3, Ms: []uint32{2, 7, 0}, Bad: []int{1}}
	if m := MergeMap(a, c); !slices.Equal(m.Ms, []uint32{5, 7, 0}) || !slices.Equal(m.Bad, []int{0, 1}) {
		t.Fatalf("merged %+v", m)
	}
}
