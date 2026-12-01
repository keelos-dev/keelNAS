package disktest

import "slices"

// Levels of a finding, and of the whole check (the worst finding).
const (
	OK   = "ok"
	Info = "info"
	Warn = "warn"
	Bad  = "bad"
)

// Finding is one thing the check says: Key names it for the page's words (diskcheck.js), Args
// fill them in, Text is the same in English (the API, logs).
type Finding struct {
	Level string `json:"level"`
	Key   string `json:"key"`
	Args  []any  `json:"args,omitempty"`
	Text  string `json:"text"`
}

// SelfTest is the disk's own test: Result "passed", "failed", "unsupported" or "aborted";
// Text what the disk said.
type SelfTest struct {
	Result string `json:"result"`
	Text   string `json:"text,omitempty"`
}

// Facts are what the verdict reads: the disk's SMART summary (hwinfo), the self-test, the speed.
type Facts struct {
	SSD, NVMe       bool
	Health          string // "passed", "failed", "" (no SMART)
	Temp            *int
	Hours           *int64
	Wear            *int // NVMe percentage used
	Reallocated     *int64
	Pending         *int64
	MediaErrors     *int64
	CriticalWarning *int
	Spare           *int
	SpareThreshold  *int
	SelfTest        *SelfTest
	Speed           *Speed
}

// Verdict is the check's answer: Level the worst of Findings.
type Verdict struct {
	Level    string    `json:"level"`
	Findings []Finding `json:"findings"`
}

// Limits for the speed (a disk far below them is worn, failing or badly connected).
const (
	hddMinMBs   = 40      // a hard disk's sequential read, anywhere on it
	ssdMinMBs   = 150     // an SSD's
	hddAvgUs    = 30000   // a hard disk's average random read: seek + rotation is 8-15 ms
	hddMaxUs    = 1000000 // one read taking a second: a sector the disk had to retry
	ssdAvgUs    = 2000
	ssdMaxUs    = 200000
	hddHotC     = 55
	ssdHotC     = 70
	wearWarnPct = 90
)

// Judge reads the facts.
func Judge(f Facts) Verdict {
	var out []Finding
	add := func(level, key, text string, args ...any) {
		out = append(out, Finding{Level: level, Key: key, Args: args, Text: text})
	}
	switch f.Health {
	case "failed":
		add(Bad, "smart_failed", "SMART says the disk is failing")
	case "":
		add(Info, "no_smart", "the disk gives no SMART data (USB adapters and some RAID cards hide it)")
	}
	if v := f.Pending; v != nil && *v > 0 {
		add(Bad, "pending", "sectors waiting to be reallocated (the disk could not read them)", *v)
	}
	if v := f.Reallocated; v != nil && *v > 0 {
		add(Warn, "reallocated", "sectors already reallocated (worn or damaged spots replaced by spares)", *v)
	}
	if v := f.MediaErrors; v != nil && *v > 0 {
		add(Warn, "media_errors", "media errors the NVMe drive logged", *v)
	}
	if v := f.CriticalWarning; v != nil && *v != 0 {
		add(Bad, "critical", "the NVMe drive raises a critical warning", *v)
	}
	if f.Spare != nil && f.SpareThreshold != nil && *f.Spare <= *f.SpareThreshold {
		add(Bad, "spare", "the NVMe drive's spare blocks are at or below its threshold", *f.Spare)
	}
	if v := f.Wear; v != nil {
		switch {
		case *v >= 100:
			add(Bad, "worn_out", "the drive has used its rated life", *v)
		case *v >= wearWarnPct:
			add(Warn, "wear", "the drive has used most of its rated life", *v)
		}
	}
	if v := f.Temp; v != nil {
		hot := hddHotC
		if f.SSD || f.NVMe {
			hot = ssdHotC
		}
		if *v >= hot {
			add(Warn, "hot", "the disk runs hot", *v)
		}
	}
	if st := f.SelfTest; st != nil {
		switch st.Result {
		case "passed":
			add(OK, "selftest_ok", "the disk's own self-test passed")
		case "failed":
			add(Bad, "selftest_failed", "the disk's own self-test failed: "+st.Text, st.Text)
		case "aborted":
			add(Warn, "selftest_aborted", "the disk's own self-test did not finish: "+st.Text, st.Text)
		case "unsupported":
			add(Info, "selftest_none", "the disk has no self-test (or does not let us start one)")
		}
	}
	if s := f.Speed; s != nil {
		if s.ReadErrors > 0 {
			add(Bad, "read_errors", "reads failed: sectors the disk could not read", s.ReadErrors)
		}
		minMBs, avgUs, maxUs := float64(hddMinMBs), float64(hddAvgUs), float64(hddMaxUs)
		if f.SSD || f.NVMe {
			minMBs, avgUs, maxUs = ssdMinMBs, ssdAvgUs, ssdMaxUs
		}
		if low := slices.Min(s.SeqMBs[:]); low > 0 && low < minMBs {
			add(Warn, "slow_seq", "sequential reads are slow somewhere on the disk (MB/s)", int(low))
		}
		if s.LatAvgUs > avgUs {
			add(Warn, "slow_random", "random reads are slow on average (ms)", s.LatAvgUs/1000)
		}
		if s.LatMaxUs > maxUs {
			add(Warn, "slow_read", "one read took very long: a sector the disk had to retry? (ms)", s.LatMaxUs/1000)
		}
	}
	level := OK
	for _, x := range out {
		if rank(x.Level) > rank(level) {
			level = x.Level
		}
	}
	if level == Info {
		level = OK
	}
	if out == nil {
		out = []Finding{}
	}
	return Verdict{Level: level, Findings: out}
}

func rank(l string) int {
	switch l {
	case Bad:
		return 3
	case Warn:
		return 2
	case Info:
		return 1
	}
	return 0
}
