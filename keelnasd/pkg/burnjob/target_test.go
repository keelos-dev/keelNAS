package burnjob

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"keelnas/pkg/disktest"
)

const testZpool = "  pool: zones\n state: ONLINE\nconfig:\n\n\tNAME STATE\n\tzones ONLINE\n\t  /dev/ada0p3 ONLINE 0 0 0\n" +
	"  pool: tank\nconfig:\n\ttank ONLINE\n\t  mirror-0 ONLINE\n\t    /dev/diskid/DISK-S4p1 ONLINE 0 0 0\n\t    /dev/da6 ONLINE 0 0 0\n"

const testConftxt = "0 DISK da5 100 512 hd 0 sc 0\n1 PART da5p1 50 512 i 1\n2 LABEL gpt/data 50 512 i 0\n1 PART da5p2 50 512 i 2\n2 ELI da5p2.eli 50 512\n" +
	"0 DISK da3 100 512 hd 0 sc 0\n0 DISK da4 100 512\n1 MIRROR mirror/gm0 100 512\n2 ELI mirror/gm0.eli 100 512\n1 MIRROR mirror/gm0 100 512\n"

func TestDevDisk(t *testing.T) {
	labels := map[string]string{"gpt/keelboot1": "ada0p2", "diskid/DISK-S4": "da4"}
	names := []string{"ada0", "da3", "da30", "da4", "ada1"}
	for dev, want := range map[string]string{"/dev/ada0p3": "ada0", "gpt/keelboot1": "ada0", "/dev/diskid/DISK-S4p1": "da4", "da30p1": "da30",
		"da3": "da3", "/dev/da3p2.eli": "da3", "ada1s1a": "ada1", "da31": "", "/dev/md0": "", "ufs/keelroot": ""} {
		if got := DevDisk(dev, labels, names); got != want {
			t.Errorf("%s: %q, want %q", dev, got, want)
		}
	}
}

func TestParseZpoolDevs(t *testing.T) {
	m := ParseZpoolDevs(testZpool)
	if len(m) != 2 || !slices.Equal(m["zones"], []string{"/dev/ada0p3"}) || !slices.Equal(m["tank"], []string{"/dev/diskid/DISK-S4p1", "/dev/da6"}) {
		t.Errorf("%v", m)
	}
	if m := ParseZpoolDevs(""); len(m) != 0 {
		t.Errorf("empty: %v", m)
	}
}

func TestGeomConsumers(t *testing.T) {
	for disk, want := range map[string]string{"da5": "eli da5p2.eli", "da3": "", "da4": "mirror mirror/gm0, eli mirror/gm0.eli", "da9": ""} {
		if got := strings.Join(GeomConsumers(testConftxt, disk), ", "); got != want {
			t.Errorf("%s: %q, want %q", disk, got, want)
		}
	}
}

func TestGather(t *testing.T) {
	run := func(name string, args ...string) (string, error) {
		switch name + " " + strings.Join(args, " ") {
		case "glabel status -s":
			return "gpt/keelboot1  N/A  ada0p2\ndiskid/DISK-S4  N/A  da4\ngpt/data  N/A  da5p1\n", nil
		case "zpool status -P":
			return testZpool, nil
		case "mount -p":
			return "/dev/ufs/keelroot / ufs rw 1 1\n/dev/gpt/data /mnt ufs rw 2 2\n", nil
		case "swapctl -l":
			return "Device:       1024-blocks     Used:\n/dev/da5p2.eli 1048576 0\n", nil
		case "sysctl -n kern.geom.conftxt":
			return testConftxt, nil
		}
		return "", nil
	}
	names := []string{"ada0", "da3", "da4", "da5", "da6"}
	tg := func(n string) disktest.BurnTarget {
		x := disktest.BurnTarget{Name: n}
		if labels := Gather(run, &x, names); labels["gpt/data"] != "da5p1" {
			t.Errorf("labels %v", labels)
		}
		return x
	}
	if x := tg("ada0"); !slices.Equal(x.Pools, []string{"zones"}) {
		t.Errorf("ada0 %+v", x)
	}
	if x := tg("da3"); disktest.BurnRefusal(x, false) != nil {
		t.Errorf("da3 %+v", x)
	}
	if x := tg("da4"); !slices.Equal(x.Pools, []string{"tank"}) || !strings.HasPrefix(x.Consumer, "mirror mirror/gm0") {
		t.Errorf("da4 %+v", x)
	}
	if x := tg("da5"); !slices.Equal(x.Mounts, []string{"/mnt"}) || !x.Swap || x.Consumer != "eli da5p2.eli" {
		t.Errorf("da5 %+v", x)
	}
}

func TestHeadWritten(t *testing.T) {
	for _, c := range []struct {
		name string
		sv   Saved
		want bool
	}{
		{"new", Saved{}, false},
		{"write, first MiB not done", Saved{Cur: &disktest.BurnState{Phase: "write", Pos: []int64{headBytes - 1, 8 << 20}}}, false},
		{"write, past the first MiB", Saved{Cur: &disktest.BurnState{Phase: "write", Pos: []int64{headBytes, 0}}}, true},
		{"write ended", Saved{Done: []disktest.BurnPhase{{Phase: "write", Done: true}}}, true},
		{"reading", Saved{Done: []disktest.BurnPhase{{Phase: "write", Done: true}}, Cur: &disktest.BurnState{Phase: "read", Pos: []int64{0, 0}}}, true},
	} {
		if got := HeadWritten(c.sv); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestHeadZero(t *testing.T) {
	p := filepath.Join(t.TempDir(), "disk")
	b := make([]byte, 2*headBytes)
	b[headBytes] = 1 // after the first MiB: not looked at
	os.WriteFile(p, b, 0o644)
	if err := HeadZero(p); err != nil {
		t.Error(err)
	}
	copy(b[512:], "EFI PART")
	os.WriteFile(p, b, 0o644)
	if err := HeadZero(p); err == nil || !strings.Contains(err.Error(), "written to") {
		t.Errorf("a partition table: %v", err)
	}
	os.WriteFile(p, b[:100], 0o644)
	if err := HeadZero(p); err == nil {
		t.Error("a short disk")
	}
}

func TestInterrupted(t *testing.T) {
	const size = 4 << 20
	before := &disktest.SmartCounts{}
	w := disktest.BurnPhase{Phase: "write", Bytes: size, Total: size, Done: true}
	for _, c := range []struct {
		name   string
		sv     Saved
		phase  string
		pos    float64
		phases int
	}{
		{"before it wrote", Saved{}, "write", 0, 0},
		{"writing", Saved{Cur: &disktest.BurnState{Phase: "write", Pos: []int64{1 << 20, 0}, T: 30}}, "write", 0.25, 1},
		{"between the phases", Saved{Done: []disktest.BurnPhase{w}}, "read", 0, 1},
		{"reading", Saved{Done: []disktest.BurnPhase{w}, Cur: &disktest.BurnState{Phase: "read", Pos: []int64{1 << 20, 1 << 20}, T: 30}}, "read", 0.5, 2},
	} {
		sv := c.sv
		sv.Key, sv.Size, sv.Streams, sv.Block, sv.Before, sv.QueueS = "S3", size, 2, 64<<10, before, 7
		r := Interrupted(sv, "the disk is not there", 0)
		if r.Interrupted != "the disk is not there" || r.InterruptPhase != c.phase || r.InterruptPos != c.pos || len(r.Phases) != c.phases || r.Phases == nil ||
			r.Size != size || r.Streams != 2 || r.QueueS != 7 || r.Before != before {
			t.Errorf("%s: %+v", c.name, r)
		}
	}
}

func TestStore(t *testing.T) {
	f := filepath.Join(t.TempDir(), "db", "burnins-running.json")
	s := &Store{Path: func() string { return f }}
	if l := s.All(); len(l) != 0 {
		t.Fatalf("no file: %v", l)
	}
	s.Put(Saved{Key: "S1", Disk: "da1", Serial: "S1", Size: 1 << 20, Streams: 2})
	ss := make([]disktest.BurnSample, 3*stateSamples)
	for i := range ss {
		ss[i] = disktest.BurnSample{T: float64(i), Pos: float64(i) / float64(len(ss))}
	}
	now := time.Date(2026, 11, 30, 1, 2, 3, 0, time.UTC)
	s.Save(Saved{Key: "S2", Disk: "da2", Serial: "S2", Cur: &disktest.BurnState{Phase: "write", Pos: []int64{5, 6}}, CurSamples: ss}, now)
	s.Forget() // read from the file, as a new process does
	l := s.All()
	slices.SortFunc(l, func(a, b Saved) int { return strings.Compare(a.Key, b.Key) })
	if len(l) != 2 || l[0].Disk != "da1" || l[0].Size != 1<<20 || !l[0].Saved.IsZero() || l[1].Disk != "da2" || !l[1].Saved.Equal(now) ||
		l[1].Cur == nil || !slices.Equal(l[1].Cur.Pos, []int64{5, 6}) || len(l[1].CurSamples) > stateSamples || len(l[1].CurSamples) == 0 {
		t.Fatalf("%+v", l)
	}
	s.Drop("S1")
	s.Drop("nothing")
	s.Forget()
	if l := s.All(); len(l) != 1 || l[0].Key != "S2" {
		t.Errorf("after Drop: %+v", l)
	}
	s.Drop("S2")
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Errorf("the file stays when empty: %v", err)
	}
	s.Forget()
	if l := s.All(); len(l) != 0 {
		t.Errorf("%+v", l)
	}
}
