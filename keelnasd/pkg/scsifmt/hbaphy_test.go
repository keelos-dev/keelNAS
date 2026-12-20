package scsifmt

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// mprutil -u 0 show devices / show adapter of a SAS3008 with four disks on its own phys
const hbaDevices = `B____T    SAS Address      Handle  Parent    Device        Speed Enc  Slot  Wdt
00   03   50000398183a51d6 0009    0001      SAS Target    12    0001 03    1
00   02   500003981839ca9a 000a    0002      SAS Target    12    0001 02    1
00   00   500003984848bc2a 000b    0003      SAS Target    12    0001 00    1
00   01   5000039848489bee 000c    0004      SAS Target    12    0001 01    1
`

const hbaAdapter = `mpr0 Adapter:
       Board Name: SAS9300-8i
        Chip Name: LSISAS3008

PhyNum  CtlrHandle  DevHandle  Disabled  Speed   Min    Max    Device
0       0001        0009       N         12      3.0    12     SAS Initiator 
1       0002        000a       N         12      3.0    12     SAS Initiator 
2       0003        000b       N         12      3.0    12     SAS Initiator 
3       0004        000c       N         12      3.0    12     SAS Initiator 
4                              N                 3.0    12     SAS Initiator 
5                              N                 3.0    12     SAS Initiator 
`

func TestParseHBA(t *testing.T) {
	d := ParseHBADevices(hbaDevices)
	if len(d) != 4 || d[1] != (HBADev{Bus: 0, Target: 2, SASAddr: "500003981839ca9a", Handle: "000a"}) {
		t.Errorf("%+v", d)
	}
	p := ParseHBAPhys(hbaAdapter)
	if len(p) != 4 || p[0] != "0009" || p[1] != "000a" || p[3] != "000c" {
		t.Errorf("%v", p)
	}
	for sim, want := range map[string]string{"mpr0": "mprutil 0", "mps12": "mpsutil 12", "ahcich3": "", "mpr": "", "umass-sim0": ""} {
		tool, unit, ok := hbaTool(sim)
		if got := strings.TrimSpace(tool + " " + unit); got != want || ok != (want != "") {
			t.Errorf("%s: %q %v", sim, got, ok)
		}
	}
}

// directHost: da2 (serial S2, target 2) on mpr0 itself; while it formats only pass2 is left,
// and it comes back as da7 once its phy went off and on.
type directHost struct {
	t      *testing.T
	cmds   []string
	state  string // attached, formatting, ready, back
	pulled bool
	offs   []string
}

func (f *directHost) run(_ context.Context, _ []byte, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.cmds = append(f.cmds, line)
	dl := "scbus0 on mpr0 bus 0:\n<TOSHIBA AL14SEB03EN 5202>  at scbus0 target 0 lun 0 (pass0,da0)\n"
	switch f.state {
	case "attached":
		dl += "<TOSHIBA AL14SEB03EN 5202>  at scbus0 target 2 lun 0 (pass2,da2)\n"
	case "formatting", "ready":
		dl += "<TOSHIBA AL14SEB03EN 5202>  at scbus0 target 2 lun 0 (pass2)\n"
	case "back":
		dl += "<TOSHIBA AL14SEB03EN 5202>  at scbus0 target 2 lun 0 (da7,pass2)\n"
	}
	devs := hbaDevices
	if f.pulled {
		devs = strings.ReplaceAll(devs, "500003981839ca9a", "")
	}
	switch {
	case line == "camcontrol devlist -v":
		return dl, nil
	case strings.HasPrefix(line, "camcontrol cmd pass2 -c 9e 10"):
		return "0 0 0 0 23 73 241 175 0 0 2 0 0", nil
	case line == "camcontrol inquiry pass2 -S", line == "camcontrol inquiry da2 -S" && f.state == "attached", line == "camcontrol inquiry da7 -S" && f.state == "back":
		return "87L0A04UFVAD\n", nil
	case line == "camcontrol inquiry pass0 -S", line == "camcontrol inquiry da0 -S":
		return "OTHER\n", nil
	case line == "mprutil -u 0 show devices":
		return devs, nil
	case line == "mprutil -u 0 show adapter":
		return hbaAdapter, nil
	}
	f.t.Errorf("unexpected command %q", line)
	return "", fmt.Errorf("unexpected")
}

func TestReattachDirectHBA(t *testing.T) {
	f := &directHost{t: t, state: "attached"}
	h := Host{Run: f.run, Sleep: func(context.Context, time.Duration) error { return nil },
		PhyOff: func(_ context.Context, dev string, phys []int, d time.Duration) error {
			f.offs = append(f.offs, fmt.Sprint(dev, phys, d >= phyOff))
			if f.state == "ready" {
				f.state = "back"
			}
			return nil
		}}
	ctx := context.Background()
	st, err := h.Prepare(ctx, "da2", "87L0A04UFVAD")
	if err != nil {
		t.Fatal(err)
	}
	if st.HBA != "mpr0" || st.SASAddr != "500003981839ca9a" || st.Expander != "" || st.BTL != "0:2:0" {
		t.Fatalf("%+v", st)
	}
	f.state = "ready"
	disk, err := h.Reattach(ctx, &st)
	if err != nil {
		t.Fatal(err)
	}
	if disk != "da7" || st.Via != "hbaphy" || !slices.Equal(f.offs, []string{"/dev/mpr0[1] true"}) {
		t.Errorf("%s %+v %q", disk, st, f.offs)
	}
	if slices.ContainsFunc(f.cmds, func(c string) bool { return strings.Contains(c, "rescan") }) {
		t.Errorf("rescanned: %q", f.cmds)
	}

	// pulled while it formatted: its SAS address is gone from the HBA, no phy is touched
	f2 := &directHost{t: t, state: "ready", pulled: true}
	h.Run = f2.run
	st2 := State{Serial: "87L0A04UFVAD", Pass: "pass2", HBA: "mpr0", SASAddr: "500003981839ca9a", BTL: "0:2:0"}
	f.offs = nil
	if _, err := h.Reattach(ctx, &st2); err == nil || !strings.Contains(err.Error(), "pulled") || len(f.offs) != 0 {
		t.Errorf("%v %q", err, f.offs)
	}
}
