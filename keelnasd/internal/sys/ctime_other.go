//go:build !linux && !freebsd

package sys

import "io/fs"

// Ctime: no status change time here; the modification time stands in for it.
func Ctime(fi fs.FileInfo) int64 { return fi.ModTime().UnixNano() }
