//go:build unix

package cmd

import (
	"io/fs"
	"syscall"
)

// sameOwner reports whether the two files have one owner and one group.
func sameOwner(a, b fs.FileInfo) bool {
	first, ok := a.Sys().(*syscall.Stat_t)
	second, also := b.Sys().(*syscall.Stat_t)
	return ok && also && first.Uid == second.Uid && first.Gid == second.Gid
}
