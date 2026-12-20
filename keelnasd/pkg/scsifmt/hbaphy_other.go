//go:build !freebsd

package scsifmt

import (
	"context"
	"errors"
	"time"
)

// HBAPhyOff: FreeBSD's mpr/mps only (hbaphy_freebsd.go).
func HBAPhyOff(context.Context, string, []int, time.Duration) error {
	return errors.New("HBA phy control needs FreeBSD's mpr/mps")
}
