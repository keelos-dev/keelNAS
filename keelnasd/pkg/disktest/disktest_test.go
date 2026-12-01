package disktest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// the read tests on a plain file standing for a disk
func TestMeasure(t *testing.T) {
	p := filepath.Join(t.TempDir(), "disk")
	if err := os.WriteFile(p, make([]byte, 16<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	var stages []string
	s, err := Measure(context.Background(), p, 16<<20, Options{SeqBytes: 4 << 20, RandTime: 200 * time.Millisecond, BlockSize: 1 << 20},
		func(st string, f float64) {
			if f < 0 || f > 1 {
				t.Errorf("%s: progress %v", st, f)
			}
			if len(stages) == 0 || stages[len(stages)-1] != st {
				stages = append(stages, st)
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	if s.SeqMBs[0] <= 0 || s.SeqMBs[2] <= 0 || s.RandQD1IOPS <= 0 || s.RandQD32IOPS <= 0 || s.ReadErrors != 0 || s.LatMaxUs < s.LatAvgUs {
		t.Errorf("%+v", s)
	}
	if len(stages) != 3 || stages[0] != "seq" || stages[1] != "rand1" || stages[2] != "rand32" {
		t.Errorf("stages %v", stages)
	}
	if _, err := Measure(context.Background(), p, 1<<20, Options{}, nil); err == nil {
		t.Error("a disk too small measured")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Measure(ctx, p, 16<<20, Options{SeqBytes: 4 << 20}, nil); err == nil {
		t.Error("cancelled but finished")
	}
}

func ptr[T any](v T) *T { return &v }

func TestJudge(t *testing.T) {
	for _, c := range []struct {
		name  string
		f     Facts
		level string
		keys  []string
	}{
		{"sound hard disk", Facts{Health: "passed", Temp: ptr(38), Reallocated: ptr(int64(0)), Pending: ptr(int64(0)),
			SelfTest: &SelfTest{Result: "passed"}, Speed: &Speed{SeqMBs: [3]float64{200, 170, 110}, LatAvgUs: 12000, LatMaxUs: 40000}},
			OK, []string{"selftest_ok"}},
		{"pending sectors", Facts{Health: "passed", Pending: ptr(int64(8)), Reallocated: ptr(int64(3))}, Bad, []string{"pending", "reallocated"}},
		{"slow and retrying hard disk", Facts{Health: "passed", Speed: &Speed{SeqMBs: [3]float64{180, 25, 90}, LatAvgUs: 45000, LatMaxUs: 2500000}},
			Warn, []string{"slow_seq", "slow_random", "slow_read"}},
		{"NVMe worn and failing", Facts{NVMe: true, Health: "failed", Wear: ptr(100), CriticalWarning: ptr(1), Spare: ptr(5), SpareThreshold: ptr(10)},
			Bad, []string{"smart_failed", "critical", "spare", "worn_out"}},
		{"no SMART, unreadable sector", Facts{SelfTest: &SelfTest{Result: "unsupported"}, Speed: &Speed{SeqMBs: [3]float64{500, 500, 500}, ReadErrors: 1}},
			Bad, []string{"no_smart", "selftest_none", "read_errors"}},
		{"SSD fine, only no self-test", Facts{SSD: true, Health: "passed", SelfTest: &SelfTest{Result: "unsupported"},
			Speed: &Speed{SeqMBs: [3]float64{520, 520, 510}, LatAvgUs: 90, LatMaxUs: 3000}}, OK, []string{"selftest_none"}},
	} {
		v := Judge(c.f)
		var keys []string
		for _, x := range v.Findings {
			keys = append(keys, x.Key)
		}
		if v.Level != c.level || len(keys) != len(c.keys) {
			t.Errorf("%s: %s %v, want %s %v", c.name, v.Level, keys, c.level, c.keys)
			continue
		}
		for i := range keys {
			if keys[i] != c.keys[i] {
				t.Errorf("%s: %v, want %v", c.name, keys, c.keys)
				break
			}
		}
	}
}
