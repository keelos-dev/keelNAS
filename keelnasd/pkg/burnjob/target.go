package burnjob

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"keelnas/pkg/disktest"
)

// Gather adds to t what FreeBSD has on disk t.Name (names: all disks, geom's): imported pools
// (zpool status -P), mounts (mount -p), swap (swapctl -l), GEOM classes other than partitions
// and labels on it (kern.geom.conftxt). It returns glabel's labels (label -> provider) for the
// caller's own checks (DevDisk). run runs a command and gives its output.
func Gather(run func(name string, args ...string) (string, error), t *disktest.BurnTarget, names []string) map[string]string {
	labels := map[string]string{} // glabel status -s: label -> provider
	glabel, _ := run("glabel", "status", "-s")
	for _, s := range strings.Split(glabel, "\n") {
		if f := strings.Fields(s); len(f) >= 3 {
			labels[f[0]] = f[2]
		}
	}
	if out, err := run("zpool", "status", "-P"); err == nil {
		for pool, devs := range ParseZpoolDevs(out) {
			for _, dev := range devs {
				if DevDisk(dev, labels, names) == t.Name && !slices.Contains(t.Pools, pool) {
					t.Pools = append(t.Pools, pool)
				}
			}
		}
		slices.Sort(t.Pools)
	}
	if out, err := run("mount", "-p"); err == nil {
		for _, l := range strings.Split(out, "\n") {
			if f := strings.Fields(l); len(f) >= 2 && DevDisk(f[0], labels, names) == t.Name {
				t.Mounts = append(t.Mounts, f[1])
			}
		}
	}
	if out, err := run("swapctl", "-l"); err == nil {
		for _, l := range strings.Split(out, "\n") {
			if f := strings.Fields(l); len(f) >= 1 && DevDisk(f[0], labels, names) == t.Name {
				t.Swap = true
			}
		}
	}
	if out, err := run("sysctl", "-n", "kern.geom.conftxt"); err == nil {
		t.Consumer = strings.Join(GeomConsumers(out, t.Name), ", ")
	}
	return labels
}

// DevDisk: the disk (of names) a device is on: /dev/da3p2, gpt/x, diskid/DISK-Xp1, da3.eli,
// ada1s1a; "" none.
func DevDisk(dev string, labels map[string]string, names []string) string {
	dev = strings.TrimPrefix(dev, "/dev/")
	for range 4 { // a label of a label's partition
		if p, ok := labels[dev]; ok {
			dev = p
			continue
		}
		found := false
		for lb, p := range labels { // a partition of a label: diskid/DISK-Xp1
			if rest, ok := strings.CutPrefix(dev, lb); ok && lb != "" && partSuffixRE.MatchString(rest) {
				dev, found = p+rest, true
				break
			}
		}
		if !found {
			break
		}
	}
	best := ""
	for _, n := range names {
		if rest, ok := strings.CutPrefix(dev, n); ok && partSuffixRE.MatchString(rest) && len(n) > len(best) {
			best = n
		}
	}
	return best
}

// partSuffixRE: what follows a disk's name in its partitions' and GEOM layers' names
var partSuffixRE = regexp.MustCompile(`^((p\d+|s\d+[a-h]?)*)(\.(eli|nop))?$`)

// ParseZpoolDevs: zpool status -P, each pool's devices (/dev/... paths).
func ParseZpoolDevs(out string) map[string][]string {
	m := map[string][]string{}
	pool := ""
	for _, l := range strings.Split(out, "\n") {
		t := strings.TrimSpace(l)
		if v, ok := strings.CutPrefix(t, "pool:"); ok {
			pool = strings.TrimSpace(v)
			continue
		}
		if f := strings.Fields(t); pool != "" && len(f) > 0 && strings.HasPrefix(f[0], "/dev/") {
			m[pool] = append(m[pool], f[0])
		}
	}
	return m
}

// GeomConsumers: GEOM classes other than partitions and labels built on disk (from
// kern.geom.conftxt: "depth class name ..." lines, depth first: a line deeper than the disk's
// right after it is on it, up to the next line as shallow as the disk).
func GeomConsumers(conftxt, disk string) []string {
	var out []string
	in, depth := false, 0
	for _, l := range strings.Split(conftxt, "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		var dp int
		if _, err := fmt.Sscan(f[0], &dp); err != nil {
			continue
		}
		if in && dp <= depth {
			in = false
		}
		if f[1] == "DISK" && f[2] == disk {
			in, depth = true, dp
			continue
		}
		if in {
			switch f[1] {
			case "PART", "LABEL", "DEV", "DISK":
			default:
				c := strings.ToLower(f[1]) + " " + f[2]
				if !slices.Contains(out, c) {
					out = append(out, c)
				}
			}
		}
	}
	return out
}

// HeadWritten: the saved run had zeroed the disk's first MiB already (the write phase ended,
// or its first stream got past it). Resumed without asking, only a disk nobody wrote to since
// may go on: a partition table or a label there now means somebody used it in between.
func HeadWritten(sv Saved) bool {
	if len(sv.Done) > 0 {
		return true
	}
	return sv.Cur != nil && sv.Cur.Phase == "write" && len(sv.Cur.Pos) > 0 && sv.Cur.Pos[0] >= headBytes
}

const headBytes = 1 << 20

// HeadZero: nil when the first MiB of dev is all zero (as the burn-in left it).
func HeadZero(dev string) error {
	f, err := os.Open(dev)
	if err != nil {
		return err
	}
	defer f.Close()
	b := make([]byte, headBytes)
	if _, err := io.ReadFull(f, b); err != nil {
		return fmt.Errorf("%s: reading its first MiB: %v", dev, err)
	}
	for _, c := range b {
		if c != 0 {
			return fmt.Errorf("%s was written to while the burn-in was not running (its first MiB is not zero any more: a partition table or a label?): not zeroed again without asking", dev)
		}
	}
	return nil
}
