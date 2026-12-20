//go:build freebsd

package scsifmt

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

// passThru is struct mpr_pass_thru / mps_pass_thru (sys/dev/mp[rs]/mp[rs]_ioctl.h).
type passThru struct {
	PtrRequest, PtrReply, PtrData                    uint64
	RequestSize, ReplySize, DataSize, DataDirection uint32
	PtrDataOut                                       uint64
	DataOutSize, Timeout                             uint32
}

// MPTIOCTL_PASS_THRU: _IOWR('I', 4, struct mpr_pass_thru)
var mptPassThru = uintptr(0xc0000000 | (uint32(unsafe.Sizeof(passThru{}))&0x1fff)<<16 | uint32('I')<<8 | 4)

type mpt struct{ f *os.File }

// pass sends one MPI request; dir: 0 none, 1 read (data from the HBA), 2 write
func (m mpt) pass(req, rep, data []byte, dir uint32) error {
	p := passThru{PtrRequest: uint64(uintptr(unsafe.Pointer(&req[0]))), PtrReply: uint64(uintptr(unsafe.Pointer(&rep[0]))),
		RequestSize: uint32(len(req)), ReplySize: uint32(len(rep)), DataDirection: dir, Timeout: 30}
	if len(data) > 0 {
		p.PtrData, p.DataSize = uint64(uintptr(unsafe.Pointer(&data[0]))), uint32(len(data))
	}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, m.f.Fd(), mptPassThru, uintptr(unsafe.Pointer(&p))); e != 0 {
		return e
	}
	return nil
}

// hardReset: SAS IO Unit Control (0x1B), PHY HARD RESET (0x07) on phy
func (m mpt) hardReset(phy int) error {
	req, rep := make([]byte, 0x2c), make([]byte, 0x14)
	req[0], req[3], req[0x0e] = 0x07, 0x1b, byte(phy)
	if err := m.pass(req, rep, nil, 0); err != nil {
		return err
	}
	if st := binary.LittleEndian.Uint16(rep[0x0e:]) & 0x7fff; st != 0 {
		return fmt.Errorf("phy %d hard reset: IOCStatus %#04x", phy, st)
	}
	return nil
}

// cfg: a Config request (0x04) on SAS IO Unit page 1 (extended page type 0x10); action 0
// header, 1 read current, 2 write current (not NVRAM: a restart of the HBA undoes it)
func (m mpt) cfg(action byte, extLen uint16, ver byte, data []byte, dir uint32) ([]byte, error) {
	req, rep := make([]byte, 0x1c), make([]byte, 0x18)
	req[0], req[3] = action, 0x04
	binary.LittleEndian.PutUint16(req[4:], extLen)
	req[6] = 0x10
	req[0x14], req[0x16], req[0x17] = ver, 1, 0x0f
	if err := m.pass(req, rep, data, dir); err != nil {
		return nil, err
	}
	if st := binary.LittleEndian.Uint16(rep[0x0e:]) & 0x7fff; st != 0 {
		return nil, fmt.Errorf("SAS IO unit page 1 (action %d): IOCStatus %#04x", action, st)
	}
	return rep, nil
}

// setDisabled sets or clears PHY DISABLE (0x08) in the phys' PhyFlags of SAS IO Unit page 1
func (m mpt) setDisabled(phys []int, off bool) error {
	h, err := m.cfg(0, 0, 0, nil, 0)
	if err != nil {
		return err
	}
	n := binary.LittleEndian.Uint16(h[4:])
	p := make([]byte, int(n)*4)
	if _, err := m.cfg(1, n, h[0x14], p, 1); err != nil {
		return err
	}
	for _, phy := range phys {
		o := 0x14 + 12*phy + 2
		if phy < 0 || phy >= int(p[0x10]) || o >= len(p) {
			return fmt.Errorf("the HBA has no phy %d", phy)
		}
		if off {
			p[o] |= 0x08
		} else {
			p[o] &^= 0x08
		}
	}
	_, err = m.cfg(2, n, p[0], p, 2)
	return err
}

// HBAPhyOff takes the HBA's (dev: /dev/mpr0, /dev/mps1) phys down for d and up again: PHY
// DISABLE in SAS IO Unit page 1 and a hard reset, the wait, then the same undone. The HBA reports
// the disk gone and back, so CAM attaches daN again (a plain rescan does not: to CAM the disk
// is unchanged). The phys are enabled again even when ctx ends during the wait.
func HBAPhyOff(ctx context.Context, dev string, phys []int, d time.Duration) error {
	f, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	m := mpt{f}
	if err := m.setDisabled(phys, true); err != nil {
		return err
	}
	var first error
	for _, p := range phys {
		if err := m.hardReset(p); err != nil && first == nil {
			first = err
		}
	}
	t := time.NewTimer(d)
	select {
	case <-t.C:
	case <-ctx.Done():
		t.Stop()
	}
	if err := m.setDisabled(phys, false); err != nil {
		return fmt.Errorf("enabling phys %v of %s again: %v", phys, dev, err)
	}
	for _, p := range phys {
		if err := m.hardReset(p); err != nil && first == nil {
			first = err
		}
	}
	return first
}
