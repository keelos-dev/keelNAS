//go:build unix

package disktest

import "syscall"

// alignedBuf is n bytes on a page boundary: a raw disk device takes only sector-aligned buffers.
func alignedBuf(n int) []byte {
	b, err := syscall.Mmap(-1, 0, n, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		return make([]byte, n)
	}
	return b
}

func freeBuf(b []byte) { syscall.Munmap(b) }

// the device is gone: ENXIO (a disk the kernel detached), ENODEV
var errNXIO, errNODEV error = syscall.ENXIO, syscall.ENODEV
