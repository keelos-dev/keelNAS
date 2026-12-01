//go:build !unix

package disktest

import "errors"

// alignedBuf: no raw devices here (tests read a plain file)
func alignedBuf(n int) []byte { return make([]byte, n) }

func freeBuf([]byte) {}

var errNXIO, errNODEV = errors.New("ENXIO"), errors.New("ENODEV")
