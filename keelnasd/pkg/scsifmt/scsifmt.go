// Package scsifmt formats a SCSI (SAS) disk with FORMAT UNIT: the burn-in's optional first phase
// (pkg/burnjob). An old SAS SSD that slowed down writes much faster after the drive rewrote all
// of its flash itself. Everything goes through camcontrol on the disk's pass device:
//
//   - FORMAT UNIT with FMTPINFO and PROTECTION FIELD USAGE so that the disk keeps its protection
//     type (SBC: 0 → FMTPINFO 00; type 1 → 10; type 2 → 11 with usage 000; type 3 → 11 with
//     usage 001), IMMED set in the short parameter list header, the header fed on stdin
//     (camcontrol format sets no FMTPINFO and turns a protected disk into type 0)
//   - progress: TEST UNIT READY answers NOT READY, format in progress, with a progress
//     indication ("Progress: NN% (x/65536) complete"); "Unit is ready" when done
//   - while it formats the kernel loses the daN periph (its probe gets "format in progress"),
//     only passN stays; afterwards a rescan does not bring daN back (to CAM the disk did not
//     change, so no periph is attached again): the disk has to go away and come back. On an SAS
//     expander the expander's phy to the disk (found by the disk's SAS address, never by a bay
//     guess) is disabled and reset (SMP PHY CONTROL); on an mpr/mps HBA itself the HBA's phys
//     to the disk (by its SAS address in mprutil/mpsutil, again never by a bay guess) are
//     disabled in SAS IO Unit page 1 (current values only) and hard reset, then enabled
//     (HBAPhyOff); the disk arrives again with a new daN. A rescan stays for other controllers
//   - after the format every block not written since fails to read: the burn-in's write phase
//     must follow at once
//
// A disk is always followed by its serial number (names move when disks come and go while one is
// detached), checked again before the format is sent and after the disk came back.
package scsifmt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Cmd runs a command, stdin fed to it (nil: none), and gives its output (stdout and stderr).
type Cmd func(ctx context.Context, stdin []byte, name string, args ...string) (string, error)

// Exec is Cmd for the real host.
func Exec(ctx context.Context, stdin []byte, name string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, name, args...)
	if stdin != nil {
		c.Stdin = bytes.NewReader(stdin)
	}
	out, err := c.CombinedOutput()
	if err != nil {
		err = fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), err
}

// State is one disk's format, saved with its burn-in (it outlives the service that runs it).
type State struct {
	Serial string `json:"serial"`
	// Disk: its name before the format (gone while it formats); after it came back, the new one
	Disk string `json:"disk"`
	Pass string `json:"pass"`          // its pass device (stays while it formats)
	BTL  string `json:"btl,omitempty"` // scbus:target:lun, for a rescan without an expander
	// Expander, Phy, SASAddr: the SMP target the disk hangs on, the phy to it, the disk's SAS
	// address there; Expander "" when it hangs on the HBA itself
	Expander string `json:"expander,omitempty"`
	Phy      int    `json:"phy,omitempty"`
	SASAddr  string `json:"sas_addr,omitempty"`
	// HBA: the mpr/mps controller (mpr0) the disk hangs on directly (no expander), SASAddr then
	// its SAS address as the HBA reports it
	HBA string `json:"hba,omitempty"`
	Prot     int    `json:"prot"` // protection type: 0 none, 1-3
	// Issued: FORMAT UNIT sent; Ready: the disk said it is ready again; Percent: its progress
	Issued  time.Time `json:"issued,omitzero"`
	Ready   time.Time `json:"ready,omitzero"`
	Percent float64   `json:"percent"`
	// Via: how the disk came back: "phy" (the expander's link reset), "hbaphy" (the HBA's phys
	// off and on), "rescan", "present" (it never went)
	Via  string `json:"via,omitempty"`
	Done bool   `json:"done,omitempty"`
}

// Dev is one device of camcontrol devlist -v.
type Dev struct {
	SIM    string // what its bus hangs on: mpr0, ahcich3, umass-sim0
	Scbus  int
	Target int
	LUN    string
	Inq    string   // vendor, product, revision
	Periph []string // da4, pass10
}

var (
	devlistBusRE = regexp.MustCompile(`^scbus(-?\d+) on (\S+) bus`)
	devlistDevRE = regexp.MustCompile(`^<(.*)>\s+at scbus(-?\d+) target (-?\d+) lun (\S+) \(([^)]*)\)`)
)

// ParseDevlist reads camcontrol devlist -v.
func ParseDevlist(out string) []Dev {
	sims := map[int]string{}
	var l []Dev
	for _, s := range strings.Split(out, "\n") {
		s = strings.TrimSpace(s)
		if m := devlistBusRE.FindStringSubmatch(s); m != nil {
			n, _ := strconv.Atoi(m[1])
			sims[n] = m[2]
			continue
		}
		m := devlistDevRE.FindStringSubmatch(s)
		if m == nil || m[5] == "" {
			continue
		}
		bus, _ := strconv.Atoi(m[2])
		tgt, _ := strconv.Atoi(m[3])
		d := Dev{SIM: sims[bus], Scbus: bus, Target: tgt, LUN: m[4], Inq: strings.TrimSpace(m[1])}
		for _, p := range strings.Split(m[5], ",") {
			d.Periph = append(d.Periph, strings.TrimSpace(p))
		}
		l = append(l, d)
	}
	return l
}

// Pass: the device's pass periph ("" none).
func (d Dev) Pass() string { return d.periph("pass") }

// Disk: its da periph ("" none: a disk that is formatting has only its pass).
func (d Dev) Disk() string { return d.periph("da") }

func (d Dev) periph(prefix string) string {
	for _, p := range d.Periph {
		if rest, ok := strings.CutPrefix(p, prefix); ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			return p
		}
	}
	return ""
}

// ParseTur reads camcontrol tur -v: ready ("Unit is ready"), or the format's progress (0..100)
// while the disk says it formats. Neither: the disk answered something else.
func ParseTur(out string) (pct float64, ready, formatting bool) {
	if strings.Contains(out, "Unit is ready") {
		return 100, true, false
	}
	if m := turProgressRE.FindStringSubmatch(out); m != nil {
		x, _ := strconv.ParseFloat(m[2], 64)
		n, _ := strconv.ParseFloat(m[3], 64)
		if n > 0 {
			pct = 100 * x / n
		} else {
			pct, _ = strconv.ParseFloat(m[1], 64)
		}
		return pct, false, true
	}
	lo := strings.ToLower(out)
	return 0, false, strings.Contains(lo, "format in progress") || strings.Contains(lo, "asc:4,4")
}

var turProgressRE = regexp.MustCompile(`Progress: (\d+)% \((\d+)/(\d+)\) complete`)

// Phy is one line of camcontrol smpphylist: an expander's phy, the SAS address attached to it
// and the periphs CAM has for that device.
type Phy struct {
	Phy    int
	Addr   string // 0x5000c50000000a01; 0x0000000000000000: nothing attached
	Periph []string
}

var phyRE = regexp.MustCompile(`^\s*(\d+)\s+(0x[0-9a-fA-F]+)(.*)$`)
var phyPeriphRE = regexp.MustCompile(`\(([^()]*)\)\s*$`)

// ParsePhyList reads camcontrol smpphylist.
func ParsePhyList(out string) []Phy {
	var l []Phy
	for _, s := range strings.Split(out, "\n") {
		m := phyRE.FindStringSubmatch(s)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		p := Phy{Phy: n, Addr: strings.ToLower(m[2])}
		if pm := phyPeriphRE.FindStringSubmatch(m[3]); pm != nil {
			for _, x := range strings.Split(pm[1], ",") {
				if x = strings.TrimSpace(x); x != "" {
					p.Periph = append(p.Periph, x)
				}
			}
		}
		l = append(l, p)
	}
	return l
}

// ParseReadCap16 reads the first 13 bytes of READ CAPACITY (16)'s answer as camcontrol prints
// them with "i1 …" (decimal numbers): the protection type (0: none, else 1-3).
func ParseReadCap16(out string) (prot int, err error) {
	f := strings.Fields(out)
	if len(f) < 13 {
		return 0, fmt.Errorf("READ CAPACITY (16): %d bytes", len(f))
	}
	b12, err := strconv.Atoi(f[12])
	if err != nil {
		return 0, fmt.Errorf("READ CAPACITY (16): %q", f[12])
	}
	if b12&1 == 0 { // PROT_EN
		return 0, nil
	}
	return (b12>>1)&7 + 1, nil // P_TYPE 0 = type 1
}

// FormatCDB is the FORMAT UNIT command and its short parameter list header that keep
// protection type prot: FMTDATA always (the header follows), IMMED in the header.
func FormatCDB(prot int) (cdb string, param []byte) {
	b1, usage := byte(0x10), byte(0)
	switch prot {
	case 1:
		b1 |= 0x80 // FMTPINFO 10b
	case 2:
		b1 |= 0xc0 // FMTPINFO 11b, usage 000b
	case 3:
		b1, usage = b1|0xc0, 1
	}
	return fmt.Sprintf("04 %02x 00 00 00 00", b1), []byte{usage, 0x02, 0, 0}
}

// Host is what the format needs of the machine: the command runner and a way to wait (both
// replaced in the tests).
type Host struct {
	Run   Cmd
	Sleep func(ctx context.Context, d time.Duration) error
	// PhyOff takes phys of an mpr/mps HBA (its device, /dev/mpr0) down for a while and up
	// again; nil: HBAPhyOff
	PhyOff func(ctx context.Context, dev string, phys []int, d time.Duration) error
}

// HBADev is one device of mprutil/mpsutil show devices.
type HBADev struct {
	Bus, Target int
	SASAddr     string // 16 hex digits, as mprutil writes it
	Handle      string // 0009
}

// ParseHBADevices reads mprutil/mpsutil show devices.
func ParseHBADevices(out string) []HBADev {
	var l []HBADev
	for _, s := range strings.Split(out, "\n") {
		f := strings.Fields(s)
		if len(f) < 4 || len(f[2]) != 16 || len(f[3]) != 4 {
			continue
		}
		b, err1 := strconv.Atoi(f[0])
		t, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		l = append(l, HBADev{Bus: b, Target: t, SASAddr: strings.ToLower(f[2]), Handle: strings.ToLower(f[3])})
	}
	return l
}

// ParseHBAPhys reads the phy table of mprutil/mpsutil show adapter: phy number → the handle of
// the device on it (phys with nothing attached are left out).
func ParseHBAPhys(out string) map[int]string {
	m := map[int]string{}
	in := false
	for _, s := range strings.Split(out, "\n") {
		f := strings.Fields(s)
		if len(f) > 0 && f[0] == "PhyNum" {
			in = true
			continue
		}
		if !in || len(f) < 3 || len(f[1]) != 4 || len(f[2]) != 4 {
			continue
		}
		n, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		if _, err := strconv.ParseUint(f[2], 16, 16); err == nil {
			m[n] = strings.ToLower(f[2])
		}
	}
	return m
}

// hbaTool: mprutil or mpsutil and the unit of an HBA's SIM name (mpr0); ok false for others
func hbaTool(sim string) (tool, unit string, ok bool) {
	for _, k := range []string{"mpr", "mps"} {
		if u, found := strings.CutPrefix(sim, k); found && u != "" {
			if _, err := strconv.Atoi(u); err == nil {
				return k + "util", u, true
			}
		}
	}
	return "", "", false
}

// hbaPhys: the phys of HBA sim that lead to the device with SAS address addr
func (h Host) hbaPhys(ctx context.Context, sim, addr string) ([]int, error) {
	tool, unit, _ := hbaTool(sim)
	out, err := h.Run(ctx, nil, tool, "-u", unit, "show", "devices")
	if err != nil {
		return nil, err
	}
	handle := ""
	for _, d := range ParseHBADevices(out) {
		if d.SASAddr == addr {
			handle = d.Handle
		}
	}
	if handle == "" {
		return nil, fmt.Errorf("%s has no device with SAS address %s now: the disk was pulled?", sim, addr)
	}
	out, err = h.Run(ctx, nil, tool, "-u", unit, "show", "adapter")
	if err != nil {
		return nil, err
	}
	var phys []int
	for n, hd := range ParseHBAPhys(out) {
		if hd == handle {
			phys = append(phys, n)
		}
	}
	if len(phys) == 0 {
		return nil, fmt.Errorf("no phy of %s leads to SAS address %s (handle %s): it hangs on an expander?", sim, addr, handle)
	}
	slices.Sort(phys)
	return phys, nil
}

func (h Host) sleep(ctx context.Context, d time.Duration) error {
	if h.Sleep != nil {
		return h.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h Host) devs(ctx context.Context) ([]Dev, error) {
	out, err := h.Run(ctx, nil, "camcontrol", "devlist", "-v")
	if err != nil {
		return nil, err
	}
	return ParseDevlist(out), nil
}

// serial: what the device (pass or da) says its serial number is
func (h Host) serial(ctx context.Context, dev string) (string, error) {
	out, err := h.Run(ctx, nil, "camcontrol", "inquiry", dev, "-S")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ErrUnsupported: the disk cannot be formatted this way (not SCSI, on USB, an ATA disk behind a
// SAS controller, no answer to READ CAPACITY (16)).
var ErrUnsupported = errors.New("FORMAT UNIT is only for SAS/SCSI disks")

// Check: nil when disk (da3) can be formatted here; its device and protection type.
func (h Host) Check(ctx context.Context, disk string) (Dev, int, error) {
	if !strings.HasPrefix(disk, "da") {
		return Dev{}, 0, fmt.Errorf("%s: %w", disk, ErrUnsupported)
	}
	devs, err := h.devs(ctx)
	if err != nil {
		return Dev{}, 0, err
	}
	for _, d := range devs {
		if d.Disk() != disk {
			continue
		}
		vendor := strings.Fields(d.Inq + " ")[0]
		switch {
		case strings.HasPrefix(d.SIM, "umass"):
			return d, 0, fmt.Errorf("%s is on USB: %w", disk, ErrUnsupported)
		case vendor == "ATA":
			return d, 0, fmt.Errorf("%s is a SATA disk: %w", disk, ErrUnsupported)
		case d.Pass() == "":
			return d, 0, fmt.Errorf("%s has no pass device: %w", disk, ErrUnsupported)
		}
		out, err := h.Run(ctx, nil, "camcontrol", "cmd", d.Pass(), "-c", "9e 10 00 00 00 00 00 00 00 00 00 00 00 20 00 00",
			"-i", "32", "i1 i1 i1 i1 i1 i1 i1 i1 i1 i1 i1 i1 i1")
		if err != nil {
			return d, 0, fmt.Errorf("%s: %w (%v)", disk, ErrUnsupported, err)
		}
		prot, err := ParseReadCap16(out)
		if err != nil {
			return d, 0, fmt.Errorf("%s: %w (%v)", disk, ErrUnsupported, err)
		}
		return d, prot, nil
	}
	return Dev{}, 0, fmt.Errorf("%s: no such disk in camcontrol devlist", disk)
}

// Prepare: what the format of disk (whose serial number must be serial) needs, found while the
// disk is still attached: its pass device, protection type, and the expander phy it hangs on.
func (h Host) Prepare(ctx context.Context, disk, serial string) (State, error) {
	d, prot, err := h.Check(ctx, disk)
	if err != nil {
		return State{}, err
	}
	if got, err := h.serial(ctx, d.Pass()); err != nil || got != serial {
		return State{}, fmt.Errorf("%s (%s) says its serial number is %q, not %s: not formatted", disk, d.Pass(), got, serial)
	}
	st := State{Serial: serial, Disk: disk, Pass: d.Pass(), BTL: fmt.Sprintf("%d:%d:%s", d.Scbus, d.Target, d.LUN), Prot: prot}
	devs, _ := h.devs(ctx)
	for _, e := range devs { // the SMP targets on the same bus: the enclosures' pass devices
		if e.Scbus != d.Scbus || e.periph("ses") == "" || e.Pass() == "" {
			continue
		}
		out, err := h.Run(ctx, nil, "camcontrol", "smpphylist", e.Pass())
		if err != nil {
			continue
		}
		for _, p := range ParsePhyList(out) {
			for _, x := range p.Periph {
				if x == disk || x == d.Pass() {
					st.Expander, st.Phy, st.SASAddr = e.Pass(), p.Phy, p.Addr
				}
			}
		}
		if st.Expander != "" {
			break
		}
	}
	if st.Expander == "" {
		if tool, unit, ok := hbaTool(d.SIM); ok {
			// its SAS address on the HBA itself (by bus and target), and a phy leading to it
			if out, err := h.Run(ctx, nil, tool, "-u", unit, "show", "devices"); err == nil {
				for _, x := range ParseHBADevices(out) {
					if x.Bus == 0 && x.Target == d.Target {
						if _, err := h.hbaPhys(ctx, d.SIM, x.SASAddr); err == nil {
							st.HBA, st.SASAddr = d.SIM, x.SASAddr
						}
					}
				}
			}
		}
	}
	return st, nil
}

// Start sends FORMAT UNIT to st's disk, its serial number checked right before.
func (h Host) Start(ctx context.Context, st *State) error {
	if got, err := h.serial(ctx, st.Pass); err != nil || got != st.Serial {
		return fmt.Errorf("%s says its serial number is %q, not %s: not formatted", st.Pass, got, st.Serial)
	}
	cdb, param := FormatCDB(st.Prot)
	if _, err := h.Run(ctx, param, "camcontrol", "cmd", st.Pass, "-c", cdb, "-o", strconv.Itoa(len(param)), "-"); err != nil {
		return fmt.Errorf("FORMAT UNIT: %v", err)
	}
	return nil
}

// Poll asks the formatting disk how far it is (st.Percent); ready: it is done. The disk is found
// by its serial number when its pass device answers with another one (renumbered after a
// restart of the service, or back already with new names).
func (h Host) Poll(ctx context.Context, st *State) (ready bool, err error) {
	if got, _ := h.serial(ctx, st.Pass); got != st.Serial {
		pass, _, err := h.find(ctx, st.Serial)
		if err != nil {
			return false, err
		}
		st.Pass = pass
	}
	out, err := h.Run(ctx, nil, "camcontrol", "tur", st.Pass, "-v")
	pct, ready, formatting := ParseTur(out)
	switch {
	case ready:
		st.Percent = 100
		return true, nil
	case formatting:
		st.Percent = pct
		return false, nil
	case err != nil:
		return false, err
	}
	return false, fmt.Errorf("%s: unexpected answer to TEST UNIT READY: %s", st.Pass, strings.TrimSpace(out))
}

// find: the pass device with that serial number and its da ("" none)
func (h Host) find(ctx context.Context, serial string) (pass, disk string, err error) {
	devs, err := h.devs(ctx)
	if err != nil {
		return "", "", err
	}
	for _, d := range devs {
		if d.Pass() == "" || strings.HasPrefix(d.SIM, "umass") {
			continue
		}
		if s, err := h.serial(ctx, d.Pass()); err == nil && s == serial {
			return d.Pass(), d.Disk(), nil
		}
	}
	return "", "", fmt.Errorf("no device with serial number %s", serial)
}

// reattachWait: how long the disk may take to come back after its link was reset or the bus
// rescanned, asked every reattachEvery; phyOff: how long the phy stays disabled
var (
	reattachWait  = 90 * time.Second
	reattachEvery = 3 * time.Second
	phyOff        = 8 * time.Second
)

// Reattach brings the formatted disk back as a da device and gives its name (st.Disk, st.Via):
// when it is there already nothing is done; on an expander its phy is disabled and reset (by the
// SAS address noted before, checked again on the expander now); else the bus is rescanned.
func (h Host) Reattach(ctx context.Context, st *State) (string, error) {
	if _, disk, err := h.find(ctx, st.Serial); err == nil && disk != "" {
		st.Disk, st.Via = disk, "present"
		return disk, nil
	}
	if st.Expander != "" {
		out, err := h.Run(ctx, nil, "camcontrol", "smpphylist", st.Expander)
		if err != nil {
			return "", fmt.Errorf("the expander %s: %v", st.Expander, err)
		}
		phy := -1
		for _, p := range ParsePhyList(out) {
			if p.Addr == st.SASAddr {
				phy = p.Phy
			}
		}
		if phy < 0 {
			return "", fmt.Errorf("no phy of expander %s has SAS address %s now: the disk was pulled?", st.Expander, st.SASAddr)
		}
		st.Phy = phy
		if _, err := h.Run(ctx, nil, "camcontrol", "smppc", st.Expander, "-p", strconv.Itoa(phy), "-o", "disable"); err != nil {
			return "", err
		}
		if err := h.sleep(ctx, phyOff); err != nil {
			return "", err
		}
		if _, err := h.Run(ctx, nil, "camcontrol", "smppc", st.Expander, "-p", strconv.Itoa(phy), "-o", "linkreset"); err != nil {
			return "", err
		}
		st.Via = "phy"
	} else if st.HBA != "" {
		phys, err := h.hbaPhys(ctx, st.HBA, st.SASAddr)
		if err != nil {
			return "", err
		}
		off := h.PhyOff
		if off == nil {
			off = HBAPhyOff
		}
		if err := off(ctx, "/dev/"+st.HBA, phys, phyOff); err != nil {
			return "", fmt.Errorf("%s phys %v off and on: %v", st.HBA, phys, err)
		}
		st.Via = "hbaphy"
	} else {
		if _, err := h.Run(ctx, nil, "camcontrol", "rescan", st.BTL); err != nil {
			h.Run(ctx, nil, "camcontrol", "rescan", "all")
		}
		st.Via = "rescan"
	}
	for t := time.Duration(0); t < reattachWait; t += reattachEvery {
		if err := h.sleep(ctx, reattachEvery); err != nil {
			return "", err
		}
		// on an expander: the device at the disk's SAS address (two disks back at once swap names;
		// a periph just attached may not answer INQUIRY yet), else by serial number
		if st.Expander != "" {
			if out, err := h.Run(ctx, nil, "camcontrol", "smpphylist", st.Expander); err == nil {
				for _, p := range ParsePhyList(out) {
					d := Dev{Periph: p.Periph}
					if p.Addr == st.SASAddr && d.Disk() != "" && d.Pass() != "" {
						st.Pass, st.Disk = d.Pass(), d.Disk()
						return st.Disk, nil
					}
				}
			}
		}
		if pass, disk, err := h.find(ctx, st.Serial); err == nil && disk != "" {
			st.Pass, st.Disk = pass, disk
			return disk, nil
		}
	}
	return "", fmt.Errorf("the disk %s did not come back after the format (%s): reseat it", st.Serial, st.Via)
}
