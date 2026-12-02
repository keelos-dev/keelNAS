package scsifmt

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const devlist = `scbus0 on mpr0 bus 0:
<VENDX HUSMM1620ASS20 K4C7>     at scbus0 target 8 lun 0 (da4,pass10)
<VENDX HUSMM1620ASS20 K4C7>     at scbus0 target 9 lun 0 (pass0,da0)
<ATA SAMSUNG MZ7LH480 404Q>     at scbus0 target 10 lun 0 (pass2,da2)
<SANDISK LB1606R  SUN1.6T S318>    at scbus0 target 11 lun 0 (pass1,da1)
<VENDX SAS EXP BP T551>         at scbus0 target 40 lun 0 (ses0,pass7)
<>                                 at scbus0 target -1 lun ffffffff ()
scbus1 on umass-sim0 bus 0:
<SanDisk Cruzer 1.00>              at scbus1 target 0 lun 0 (da9,pass9)
scbus-1 on xpt0 bus 0:
<>                                 at scbus-1 target -1 lun ffffffff (xpt0)
`

func TestParseDevlist(t *testing.T) {
	l := ParseDevlist(devlist)
	if len(l) != 7 {
		t.Fatalf("%d: %+v", len(l), l)
	}
	d := l[0]
	if d.SIM != "mpr0" || d.Scbus != 0 || d.Target != 8 || d.LUN != "0" || d.Disk() != "da4" || d.Pass() != "pass10" || !strings.HasPrefix(d.Inq, "VENDX") {
		t.Errorf("%+v", d)
	}
	if l[1].Disk() != "da0" || l[1].Pass() != "pass0" {
		t.Errorf("%+v", l[1])
	}
	if l[4].Disk() != "" || l[4].periph("ses") != "ses0" || l[4].Pass() != "pass7" {
		t.Errorf("expander %+v", l[4])
	}
	if l[5].SIM != "umass-sim0" || l[5].Disk() != "da9" {
		t.Errorf("usb %+v", l[5])
	}
}

func TestParseTur(t *testing.T) {
	for _, c := range []struct {
		out              string
		pct              float64
		ready, formating bool
	}{
		{"Unit is ready\n", 100, true, false},
		{`(pass4:mpr0:0:14:0): TEST UNIT READY. CDB: 00 00 00 00 00 00
(pass4:mpr0:0:14:0): CAM status: SCSI Status Error
(pass4:mpr0:0:14:0): SCSI status: Check Condition
(pass4:mpr0:0:14:0): SCSI sense: NOT READY asc:4,4 (Logical unit not ready, format in progress)
(pass4:mpr0:0:14:0): Progress: 37% (24576/65536) complete
(pass4:mpr0:0:14:0): Field Replaceable Unit: 0
`, 37.5, false, true},
		{"(pass4:mpr0:0:14:0): SCSI sense: NOT READY asc:4,4 (Logical unit not ready, format in progress)\n", 0, false, true},
		{"(pass4:mpr0:0:14:0): SCSI sense: NOT READY asc:3a,0 (Medium not present)\n", 0, false, false},
	} {
		pct, ready, f := ParseTur(c.out)
		if pct != c.pct || ready != c.ready || f != c.formating {
			t.Errorf("%q: %v %v %v", c.out, pct, ready, f)
		}
	}
}

const phylist = `
25 PHYs:
PHY  Attached SAS Address
  0  0x5000c50000000a01   <VENDX HUSMM1620ASS20 K4C7>    (da4,pass10)
  1  0x5000c50000000a02   <VENDX HUSMM1620ASS20 K4C7>    (pass0,da0)
  2  0x0000000000000000
  3  0x5000c50000000a03   <SANDISK LB1606R  SUN1.6T S318>   (pass1,da1)
 14  0x5000c50000000aff
`

func TestParsePhyList(t *testing.T) {
	l := ParsePhyList(phylist)
	if len(l) != 5 {
		t.Fatalf("%+v", l)
	}
	if l[0].Phy != 0 || l[0].Addr != "0x5000c50000000a01" || !slices.Equal(l[0].Periph, []string{"da4", "pass10"}) {
		t.Errorf("%+v", l[0])
	}
	if l[2].Phy != 2 || len(l[2].Periph) != 0 || l[4].Phy != 14 || len(l[4].Periph) != 0 {
		t.Errorf("%+v %+v", l[2], l[4])
	}
}

func TestReadCapAndCDB(t *testing.T) {
	for _, c := range []struct {
		out  string
		prot int
		cdb  string
		p0   byte
	}{
		{"0 0 0 0 23 73 241 175 0 0 2 0 3 ", 2, "04 d0 00 00 00 00", 0}, // P_TYPE 1, PROT_EN
		{"0 0 0 0 186 77 74 175 0 0 2 0 0", 0, "04 10 00 00 00 00", 0},
		{"0 0 0 0 186 77 74 175 0 0 2 0 1", 1, "04 90 00 00 00 00", 0},
		{"0 0 0 0 186 77 74 175 0 0 2 0 5", 3, "04 d0 00 00 00 00", 1},
	} {
		prot, err := ParseReadCap16(c.out)
		if err != nil || prot != c.prot {
			t.Errorf("%q: %d %v", c.out, prot, err)
		}
		cdb, p := FormatCDB(prot)
		if cdb != c.cdb || len(p) != 4 || p[0] != c.p0 || p[1] != 2 || p[2] != 0 || p[3] != 0 {
			t.Errorf("type %d: %s % x", prot, cdb, p)
		}
	}
	if _, err := ParseReadCap16("0 0 1"); err == nil {
		t.Error("short answer taken")
	}
}

// fakeHost is a SAS HBA with an expander: da4 (serial S4) formats, is gone while it does, and
// comes back as da6 (another disk took da4) after its phy was reset.
type fakeHost struct {
	t      *testing.T
	cmds   []string
	stdin  [][]byte
	state  string // attached, formatting, ready, back
	polls  int
	pullAt bool // the disk was pulled: its SAS address is gone from the expander
}

func (f *fakeHost) run(_ context.Context, stdin []byte, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.cmds = append(f.cmds, line)
	if stdin != nil {
		f.stdin = append(f.stdin, stdin)
	}
	dl := `scbus0 on mpr0 bus 0:
<VENDX HUSMM1620ASS20 K4C7>     at scbus0 target 9 lun 0 (pass0,da0)
<VENDX SAS EXP BP T551>         at scbus0 target 40 lun 0 (ses0,pass7)
`
	pl := "  1  0x5000000000000001   <VENDX X>    (pass0,da0)\n"
	switch f.state {
	case "attached":
		dl += "<VENDX HUSMM1620ASS20 K4C7>     at scbus0 target 8 lun 0 (da4,pass10)\n"
		pl += "  0  0x5000000000000004   <VENDX X>    (da4,pass10)\n"
	case "formatting", "ready":
		dl += "<VENDX HUSMM1620ASS20 K4C7>     at scbus0 target 8 lun 0 (pass10)\n<OTHER DISK 1>     at scbus0 target 12 lun 0 (da4,pass11)\n"
		pl += "  0  0x5000000000000004   <VENDX X>    (pass10)\n"
	case "back":
		dl += "<VENDX HUSMM1620ASS20 K4C7>     at scbus0 target 13 lun 0 (da6,pass12)\n<OTHER DISK 1>     at scbus0 target 12 lun 0 (da4,pass11)\n"
		pl += "  0  0x5000000000000004   <VENDX X>    (da6,pass12)\n"
	}
	if f.pullAt {
		pl = "  1  0x5000000000000001   <VENDX X>    (pass0,da0)\n  0  0x0000000000000000\n"
	}
	switch {
	case line == "camcontrol devlist -v":
		return dl, nil
	case strings.HasPrefix(line, "camcontrol cmd pass10 -c 9e 10"):
		return "0 0 0 0 23 73 241 175 0 0 2 0 3", nil
	case strings.HasPrefix(line, "camcontrol inquiry "):
		dev := args[1]
		switch {
		case dev == "pass10" && f.state != "back", dev == "pass12" && f.state == "back", dev == "da6" && f.state == "back":
			return "   S4\n", nil
		case dev == "da4" && f.state == "attached":
			return "   S4\n", nil
		case dev == "pass0" || dev == "da0":
			return "S0\n", nil
		case dev == "pass11" || dev == "da4":
			return "OTHER\n", nil
		}
		return "", fmt.Errorf("no %s", dev)
	case line == "camcontrol smpphylist pass7":
		return pl, nil
	case strings.HasPrefix(line, "camcontrol cmd pass10 -c 04"):
		f.state = "formatting"
		return "", nil
	case line == "camcontrol tur pass10 -v":
		f.polls++
		if f.polls >= 3 {
			f.state = "ready"
			return "Unit is ready\n", nil
		}
		return fmt.Sprintf("(pass10:mpr0:0:8:0): SCSI sense: NOT READY asc:4,4 (Logical unit not ready, format in progress)\n(pass10:mpr0:0:8:0): Progress: %d%% (%d/65536) complete\n", f.polls*40, f.polls*40*65536/100), fmt.Errorf("exit 1")
	case line == "camcontrol smppc pass7 -p 0 -o disable":
		return "", nil
	case line == "camcontrol smppc pass7 -p 0 -o linkreset":
		if f.state == "ready" {
			f.state = "back"
		}
		return "", nil
	}
	f.t.Errorf("unexpected command %q", line)
	return "", fmt.Errorf("unexpected")
}

func TestFormatFlow(t *testing.T) {
	f := &fakeHost{t: t, state: "attached"}
	slept := time.Duration(0)
	h := Host{Run: f.run, Sleep: func(_ context.Context, d time.Duration) error { slept += d; return nil }}
	ctx := context.Background()
	if _, err := h.Prepare(ctx, "da4", "S9"); err == nil {
		t.Fatal("a wrong serial number was taken")
	}
	st, err := h.Prepare(ctx, "da4", "S4")
	if err != nil {
		t.Fatal(err)
	}
	if st.Pass != "pass10" || st.Expander != "pass7" || st.Phy != 0 || st.SASAddr != "0x5000000000000004" || st.Prot != 2 || st.BTL != "0:8:0" {
		t.Fatalf("%+v", st)
	}
	if err := h.Start(ctx, &st); err != nil {
		t.Fatal(err)
	}
	if len(f.stdin) != 1 || string(f.stdin[0]) != "\x00\x02\x00\x00" || !slices.Contains(f.cmds, "camcontrol cmd pass10 -c 04 d0 00 00 00 00 -o 4 -") {
		t.Fatalf("%q %q", f.cmds, f.stdin)
	}
	for i := 1; ; i++ {
		ready, err := h.Poll(ctx, &st)
		if err != nil {
			t.Fatal(err)
		}
		if ready {
			break
		}
		if st.Percent != float64(i*40*65536/100)*100/65536 {
			t.Errorf("poll %d: %v", i, st.Percent)
		}
	}
	disk, err := h.Reattach(ctx, &st)
	if err != nil {
		t.Fatal(err)
	}
	if disk != "da6" || st.Disk != "da6" || st.Pass != "pass12" || st.Via != "phy" || slept < phyOff {
		t.Errorf("%s %+v slept %v", disk, st, slept)
	}
	i, j := slices.Index(f.cmds, "camcontrol smppc pass7 -p 0 -o disable"), slices.Index(f.cmds, "camcontrol smppc pass7 -p 0 -o linkreset")
	if i < 0 || j < i {
		t.Errorf("%q", f.cmds)
	}
}

func TestFormatChecks(t *testing.T) {
	f := &fakeHost{t: t, state: "attached"}
	h := Host{Run: f.run, Sleep: func(context.Context, time.Duration) error { return nil }}
	for _, d := range []string{"ada0", "nda1"} {
		if _, _, err := h.Check(context.Background(), d); err == nil {
			t.Errorf("%s taken", d)
		}
	}
	// a disk pulled while it formatted: its SAS address is not on the expander any more
	st := State{Serial: "S4", Pass: "pass10", Expander: "pass7", Phy: 0, SASAddr: "0x5000000000000004"}
	f.state, f.pullAt = "ready", true
	if _, err := h.Reattach(context.Background(), &st); err == nil || !strings.Contains(err.Error(), "pulled") {
		t.Errorf("%v", err)
	}
	if slices.ContainsFunc(f.cmds, func(c string) bool { return strings.Contains(c, "smppc") }) {
		t.Errorf("a phy was reset without its SAS address: %q", f.cmds)
	}
}
