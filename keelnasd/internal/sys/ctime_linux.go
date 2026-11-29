//go:build linux

package sys

import (
	"io/fs"
	"syscall"
)

// Ctime is a file's status change time in nanoseconds (the modification time when the
// system's stat is not at hand).
func Ctime(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Ctim.Sec)*1e9 + int64(st.Ctim.Nsec)
	}
	return fi.ModTime().UnixNano()
}
