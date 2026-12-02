package disktest

import (
	"fmt"
	"strings"

	"keelnas/pkg/smart"
)

// SmartCounts are the error counters a burn-in compares before and after (smart.Info.Counts).
type SmartCounts = smart.Counts

// BurnRereadsPerTB: rereads (SmartCounts.ReadRereads) per TB read back an SSD may add before the
// verdict warns. Measured on Sun 1.6T SAS SSDs: reading data years old cost 530 000-560 000
// per TB (charge loss); the same disks' freshly written zeros 0-200 per TB. A burn-in reads what it
// just wrote, so a disk over the line is one whose cells cannot hold a fresh charge.
const BurnRereadsPerTB = 1000

// burnReadBytes: what the read-back phase read.
func burnReadBytes(r BurnResult) int64 {
	var n int64
	for _, p := range r.Phases {
		if p.Phase == "read" {
			n += p.Bytes
		}
	}
	return n
}

// Limits of the burn-in's verdict. A sound disk writes and reads at an even speed over all of
// it (good SAS SSDs measured at 150-240 MB/s write, ~440 read); a weak one crawls for hours at
// a fraction of that, a bad one stops answering (a 4 MiB write not done in the 60 s CAM timeout).
const (
	// BurnStallWarnS: an interval (10 s) in which none of the streams finished an I/O is a
	// stall; one this long (seconds, intervals in a row) makes the verdict a warning
	BurnStallWarnS = 30
	// BurnSlowFrac: an interval slower than this fraction of the phase's median is a slow spot
	BurnSlowFrac = 0.2
	// burnSlowMinSamples: the median means something only over a few intervals
	burnSlowMinSamples = 3
)

// BurnLinkErrors: link errors (a SAS phy's invalid DWORDs, disparity errors, lost syncs, reset
// problems, added up) the run may add before the verdict blames the link; fewer are noted only
const BurnLinkErrors = 10

// LinkGrowth: how much the SAS phys' link error counters grew from before to after, and the
// counters that grew ("invalid DWORD 0 → 1245", …), per phy.
func LinkGrowth(before, after *SmartCounts) (grew int64, what []string) {
	if before == nil || after == nil {
		return 0, nil
	}
	for _, a := range after.Phys {
		for _, b := range before.Phys {
			if a.Port != b.Port || a.Phy != b.Phy {
				continue
			}
			for _, c := range []struct {
				n      string
				ba, aa int64
			}{{"invalid DWORD", b.InvalidDword, a.InvalidDword}, {"running disparity", b.Disparity, a.Disparity},
				{"loss of DWORD sync", b.LossSync, a.LossSync}, {"phy reset problem", b.ResetProblem, a.ResetProblem}} {
				if c.aa > c.ba {
					grew += c.aa - c.ba
					what = append(what, fmt.Sprintf("port %d %s %d → %d", a.Port, c.n, c.ba, c.aa))
				}
			}
		}
	}
	return grew, what
}

// JudgeBurnIn reads a run and the counters before and after (either may be nil). When the SAS
// link's error counters grew by BurnLinkErrors or more, the link (cable, backplane, slot) is
// blamed: the failed I/Os, data that did not read back and a drop are listed but not held
// against the disk.
func JudgeBurnIn(r BurnResult, before, after *SmartCounts) Verdict {
	var out []Finding
	linkGrew, linkWhat := LinkGrowth(before, after)
	// the link is blamed only when the run also went wrong (I/O failed, data not zero, stalls, a
	// drop); grown counters on an otherwise clean run are a noisy link: watch the slot
	trouble := r.Dropped || r.Aborted != ""
	for _, p := range r.Phases {
		trouble = trouble || p.Errors > 0 || p.NotZero > 0 || p.LongestS >= BurnStallWarnS
	}
	link := linkGrew >= BurnLinkErrors && trouble
	add := func(level, key, text string, args ...any) {
		if link && level == Bad && (key == "dropped" || key == "write_errors" || key == "burn_read_errors" || key == "not_zero" || key == "aborted") {
			level = Info // the link's doing, most likely: said by "link_errors"
		}
		out = append(out, Finding{Level: level, Key: key, Args: args, Text: text})
	}
	if link {
		add(Bad, "link_errors", "the link to the disk had errors during the run ("+strings.Join(linkWhat, ", ")+"): check the slot, reseat the disk or try another slot; the disk itself is not judged", strings.Join(linkWhat, ", "))
	} else if linkGrew >= BurnLinkErrors {
		add(Warn, "link_noisy", "the link to the disk counted errors during the run ("+strings.Join(linkWhat, ", ")+") but every I/O went through: watch this slot", strings.Join(linkWhat, ", "))
	} else if linkGrew > 0 {
		add(Info, "link_errors_few", "a few link errors during the run: "+strings.Join(linkWhat, ", "), strings.Join(linkWhat, ", "))
	}
	if r.Aborted != "" {
		add(Bad, "aborted", "stopped early, nearly every I/O failed: "+r.Aborted, r.Aborted)
	}
	if r.Dropped {
		add(Bad, "dropped", "the disk dropped out during the test: "+r.DropErr, r.DropErr)
	}
	for _, p := range r.Phases {
		if p.Errors > 0 {
			key := "write_errors"
			if p.Phase == "read" {
				key = "burn_read_errors"
			}
			add(Bad, key, fmt.Sprintf("%d %ss failed", p.Errors, p.Phase), p.Errors)
		}
		if p.NotZero > 0 {
			add(Bad, "not_zero", "blocks did not read back as zeros (the disk returned other data than was written)", p.NotZero)
		}
		if p.LongestS >= BurnStallWarnS {
			add(Warn, "stall", fmt.Sprintf("%s: the disk did not finish any I/O for %.0f s", p.Phase, p.LongestS), p.Phase, int(p.LongestS))
		} else if len(p.Stalls) > 0 {
			add(Info, "stall_short", fmt.Sprintf("%s: %d short stalls", p.Phase, len(p.Stalls)), p.Phase, len(p.Stalls))
		}
		if full := fullSamples(p); full >= burnSlowMinSamples && p.MedMBs > 0 && p.MinMBs < BurnSlowFrac*p.MedMBs {
			add(Warn, "slow_spot", fmt.Sprintf("%s: the slowest interval was %.0f MB/s, the median %.0f MB/s", p.Phase, p.MinMBs, p.MedMBs), p.Phase, int(p.MinMBs), int(p.MedMBs))
		}
	}
	if r.Stopped {
		add(Warn, "stopped", "stopped before the end: the disk was not tested all over")
	}
	if r.Interrupted != "" {
		add(Warn, "interrupted", fmt.Sprintf("interrupted by a restart at %.0f %% of %s; not resumed: %s", 100*r.InterruptPos, r.InterruptPhase, r.Interrupted),
			r.InterruptPhase, int(100*r.InterruptPos), r.Interrupted)
	}
	if len(r.Resumes) > 0 {
		add(Info, "resumed", fmt.Sprintf("went on after %d restart(s)", len(r.Resumes)), len(r.Resumes))
	}
	if before != nil && after != nil {
		grew := func(level, key, text string, a, b *int64) {
			if a != nil && b != nil && *b > *a {
				add(level, key, fmt.Sprintf("%s: %d → %d", text, *a, *b), *a, *b)
			}
		}
		grew(Bad, "grown_defects", "grown defects (blocks the disk replaced)", before.GrownDefects, after.GrownDefects)
		grew(Bad, "read_uncorrected", "uncorrected read errors", before.ReadUncorrected, after.ReadUncorrected)
		grew(Bad, "write_uncorrected", "uncorrected write errors", before.WriteUncorrected, after.WriteUncorrected)
		grew(Bad, "pending_grew", "sectors waiting to be reallocated", before.Pending, after.Pending)
		grew(Bad, "offline_uncorr", "offline uncorrectable sectors", before.OfflineUncorr, after.OfflineUncorr)
		grew(Bad, "reported_uncorr", "reported uncorrectable errors", before.ReportedUncorr, after.ReportedUncorr)
		grew(Bad, "media_grew", "NVMe media errors", before.MediaErrors, after.MediaErrors)
		grew(Warn, "realloc_grew", "reallocated sectors", before.Reallocated, after.Reallocated)
		// per TB read back, and only for an SSD: a hard disk's rereads mean something else (and
		// differ by maker); there the numbers are shown, not judged
		if a, b := before.ReadRereads, after.ReadRereads; a != nil && b != nil && *b > *a && after.Rotation != nil && *after.Rotation == 0 {
			if tb := float64(burnReadBytes(r)) / 1e12; tb > 0 {
				if per := float64(*b-*a) / tb; per >= BurnRereadsPerTB {
					add(Warn, "rereads_grew", fmt.Sprintf("reads right only after reading again: %d → %d, %.0f per TB read (weak flash: data may not keep long without power)", *a, *b, per), *a, *b, int64(per))
				}
			}
		}
		if before.Health != "failed" && after.Health == "failed" {
			add(Bad, "smart_failed", "SMART says the disk is failing")
		}
	}
	if after != nil && after.CriticalWarning != nil && *after.CriticalWarning != 0 {
		add(Bad, "critical", "the NVMe drive raises a critical warning", *after.CriticalWarning)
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

// fullSamples: the phase's intervals the min/median are over (no stalls, not a short last one)
func fullSamples(p BurnPhase) int {
	longest := 0.0
	for _, s := range p.Samples {
		longest = max(longest, s.Dt)
	}
	n := 0
	for _, s := range p.Samples {
		if !s.Stall && s.Dt >= longest/2 {
			n++
		}
	}
	return n
}

// BurnTarget is what the caller knows about a disk before it writes all of it (the caller
// gathers it, BurnRefusal reads it).
type BurnTarget struct {
	Name     string
	USB      bool     // on USB (a stick, an enclosure): only when the request says so
	Mode     string   // geom's open counts (r0w0e0: nothing has it open)
	Boot     []string // the keelOS boot partitions on it (gpt/keelboot*), or "booted from it"
	Pools    []string // ZFS pools (imported: zpool status -P) with a vdev on it or one of its partitions
	Foreign  string   // the label of a pool not imported, as install.ForeignPool.Text says it
	Mounts   []string // mount points of it or its partitions
	Guests   []string // guests that have it as a whole disk or its controller passed through
	Swap     bool
	Consumer string // another GEOM class holding it (mirror, eli, ...)
}

// BurnRefusal: why the disk may not be burnt in (nil: it may). Every reason is listed.
func BurnRefusal(t BurnTarget, allowUSB bool) error {
	var why []string
	if len(t.Boot) > 0 {
		why = append(why, "it holds the system itself ("+strings.Join(t.Boot, ", ")+")")
	}
	if len(t.Pools) > 0 {
		why = append(why, "it is in ZFS pool "+strings.Join(t.Pools, ", "))
	}
	if t.Foreign != "" {
		why = append(why, "it carries "+t.Foreign+": import the pool or clear its labels first")
	}
	if len(t.Mounts) > 0 {
		why = append(why, "it is mounted on "+strings.Join(t.Mounts, ", "))
	}
	if t.Swap {
		why = append(why, "it is swap")
	}
	if len(t.Guests) > 0 {
		why = append(why, "it is given to guest "+strings.Join(t.Guests, ", "))
	}
	if t.Consumer != "" {
		why = append(why, "GEOM "+t.Consumer+" uses it")
	}
	if t.Mode != "" && t.Mode != "r0w0e0" && len(why) == 0 {
		why = append(why, "something on the host has it open (geom mode "+t.Mode+")")
	}
	if t.USB && !allowUSB {
		why = append(why, "it is on USB (say allow_usb to test it anyway)")
	}
	if len(why) == 0 {
		return nil
	}
	return fmt.Errorf("%s cannot be zeroed: %s", t.Name, strings.Join(why, "; "))
}

// BurnConfirm checks the typed confirmation: the disk's serial number exactly (its name when it
// has none).
func BurnConfirm(name, serial, confirm string) error {
	want := serial
	if want == "" {
		want = name
	}
	if confirm == "" {
		return fmt.Errorf("confirm: type the serial number of %s (%s): everything on it is erased", name, want)
	}
	if confirm != want {
		return fmt.Errorf("confirm %q is not the serial number of %s (%s)", confirm, name, want)
	}
	return nil
}
