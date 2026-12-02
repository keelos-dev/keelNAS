package burnjob

import (
	"slices"
	"time"

	"keelnas/pkg/disktest"
)

// The overview of burn-ins, to compare disks (keelOS's GET /v1/host/hardware/burnins, keelnasd's
// GET /v1/hardware/burnins): one Summary per disk, its newest burn-in, finished (SummaryOf) or
// running (SummaryOfRunning). Both sides build it here, so that one page shows both.

// Summary is one disk's newest burn-in.
type Summary struct {
	Serial   string `json:"serial,omitempty"`
	Model    string `json:"model,omitempty"`
	Disk     string `json:"disk,omitempty"`      // its name now ("" not there now)
	DiskThen string `json:"disk_then,omitempty"` // its name in the run
	Size     int64  `json:"size"`
	// State: running, done, stopped, interrupted, dropped (the disk went away), failed
	State   string    `json:"state"`
	Phase   string    `json:"phase,omitempty"`   // running: write, read
	Percent float64   `json:"percent,omitempty"` // running: of the whole run
	Started time.Time `json:"started"`
	// DurationS: wall time from start to end (or now); GapS: of it the time the service was gone
	// (resumes' gaps); Resumes: how often it went on
	DurationS float64 `json:"duration_s"`
	GapS      float64 `json:"gap_s,omitempty"`
	// QueueS: of it the time in the queue (the machine was full); Queued: it waits now
	QueueS  float64               `json:"queue_s,omitempty"`
	Queued  bool                  `json:"queued,omitempty"`
	Resumes int                   `json:"resumes,omitempty"`
	Verdict *disktest.Verdict     `json:"verdict,omitempty"` // nil while running
	Phases  []PhaseSummary        `json:"phases"`
	Before  *disktest.SmartCounts `json:"smart_before,omitempty"`
	After   *disktest.SmartCounts `json:"smart_after,omitempty"`
	Older   int                   `json:"older"` // the disk's earlier burn-ins kept (its history)
	// Formatted: the run began with FORMAT UNIT (sent; Saved.Format)
	Formatted bool `json:"formatted,omitempty"`
}

// PhaseSummary is one phase of it.
type PhaseSummary struct {
	Phase    string                `json:"phase"`
	Done     bool                  `json:"done"`
	Percent  float64               `json:"percent"`
	AvgMBs   float64               `json:"avg_mbs"`
	MinMBs   float64               `json:"min_mbs"`
	MedMBs   float64               `json:"median_mbs"`
	MaxMBs   float64               `json:"max_mbs"`
	Stalls   int                   `json:"stalls"`
	LongestS float64               `json:"longest_stall_s,omitempty"`
	Errors   int                   `json:"errors"`
	NotZero  int64                 `json:"not_zero"`
	Samples  []disktest.BurnSample `json:"samples"`
}

// SummarySamples: samples per phase in the overview
const SummarySamples = 200

func phaseSummary(p disktest.BurnPhase) PhaseSummary {
	s := PhaseSummary{Phase: p.Phase, Done: p.Done, AvgMBs: p.AvgMBs, MinMBs: p.MinMBs, MedMBs: p.MedMBs, MaxMBs: p.MaxMBs,
		Stalls: len(p.Stalls), LongestS: p.LongestS, Errors: p.Errors, NotZero: p.NotZero,
		Samples: disktest.ThinSamples(slices.Clone(p.Samples), SummarySamples)}
	if p.Total > 0 {
		s.Percent = 100 * float64(p.Bytes) / float64(p.Total)
	}
	if s.Samples == nil {
		s.Samples = []disktest.BurnSample{}
	}
	return s
}

// gaps: the time the service was gone while it ran (the queue's waits are QueueS)
func gaps(rs []disktest.BurnResume) (gap float64) {
	for _, r := range rs {
		if r.Why == "" {
			gap += r.GapS
		}
	}
	return gap
}

// SummaryOf is a finished (stopped, interrupted …) burn-in r of the disk (serial, model, called
// diskThen in the run) with its times and verdict. Disk (its name now) and Older are the caller's.
func SummaryOf(serial, model, diskThen string, started, finished time.Time, verdict disktest.Verdict, r *Result) Summary {
	s := Summary{Serial: serial, Model: model, DiskThen: diskThen, Size: r.Size, Started: started,
		DurationS: finished.Sub(started).Seconds(), GapS: gaps(r.Resumes), QueueS: r.QueueS, Resumes: len(r.Resumes), Verdict: &verdict,
		Before: r.Before, After: r.After, Phases: []PhaseSummary{}, Formatted: r.Format != nil && !r.Format.Issued.IsZero()}
	switch {
	case r.Interrupted != "":
		s.State = "interrupted"
	case r.Dropped:
		s.State = "dropped"
	case r.Stopped:
		s.State = "stopped"
	case len(r.Phases) == 2 && r.Phases[0].Done && r.Phases[1].Done:
		s.State = "done"
	default:
		s.State = "failed"
	}
	for _, p := range r.Phases {
		s.Phases = append(s.Phases, phaseSummary(p))
	}
	return s
}

// SummaryOfRunning is the running burn-in st (Live.Status) of a disk of model as of now: the
// phases so far from its samples. Older is the caller's.
func SummaryOfRunning(st State, model string, now time.Time) Summary {
	s := Summary{Serial: st.Serial, Model: model, Disk: st.Disk, DiskThen: st.Disk, Size: st.Size, State: "running", Phase: st.Phase, Percent: st.Percent,
		Started: st.Started, DurationS: now.Sub(st.Started).Seconds(), GapS: gaps(st.Resumes), QueueS: st.QueueS, Queued: st.Queued, Resumes: len(st.Resumes),
		Before: st.Before, Phases: []PhaseSummary{}, Formatted: st.Format != nil}
	for _, ph := range []string{"write", "read"} {
		ss := st.Samples[ph]
		if len(ss) == 0 {
			continue
		}
		p := PhaseSummary{Phase: ph, Samples: disktest.ThinSamples(slices.Clone(ss), SummarySamples)}
		p.MinMBs, p.MedMBs, p.MaxMBs = disktest.SpreadOf(ss)
		var b int64
		var secs float64
		for _, x := range ss {
			b += x.Bytes
			secs += x.Dt
			if x.Stall {
				p.Stalls++
			}
		}
		if secs > 0 {
			p.AvgMBs = float64(b) / secs / 1e6
		}
		p.Percent = 100 * ss[len(ss)-1].Pos
		p.Done = ph == "write" && st.Phase == "read"
		s.Phases = append(s.Phases, p)
	}
	return s
}
