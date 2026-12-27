//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package cmd

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// maxLinks is how many links Linux follows for one path.
const maxLinks = 40

// descriptorNamed returns the descriptor that path names, as /dev/fd/N,
// /proc/self/fd/N, /dev/stdin and links to them do. Links are followed one at a
// time: Linux shows /proc/self/fd/N as a link too, which leads on to the file.
func descriptorNamed(path string) (int, bool) {
	for range maxLinks {
		dir, name := filepath.Split(path)
		if fd, err := strconv.ParseUint(name, 10, 31); err == nil && isDescriptorDir(cmp.Or(dir, ".")) {
			return int(fd), true
		}
		target, err := os.Readlink(path)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			// Not Join, which drops "link/.." as text.
			target = dir + target
		}
		path = target
	}
	return 0, false
}

// isDescriptorDir reports whether dir lists the descriptors of this process.
func isDescriptorDir(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for _, known := range []string{"/dev/fd", "/proc/self/fd"} {
		if held, err := os.Stat(known); err == nil && os.SameFile(info, held) {
			return true
		}
	}
	return false
}

// writeDescriptor writes data through fd as the shell's >&N does: at its
// position, or at the end in append mode. Opening its name would not do, as
// Linux opens the file anew, at its start and without the append mode.
func writeDescriptor(fd int, data []byte) error {
	// Go opens every file close-on-exec, and nothing that was inherited can be.
	flags, err := fcntl(fd, syscall.F_GETFD)
	if err != nil || flags&syscall.FD_CLOEXEC != 0 {
		return fmt.Errorf("descriptor %d was not given to cartographer", fd)
	}
	// A copy shares the position and the mode, and closing it leaves fd open.
	duplicate, err := fcntl(fd, syscall.F_DUPFD_CLOEXEC)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(duplicate), "")
	_, err = file.Write(data)
	return cmp.Or(err, file.Close())
}

// fcntl runs a command of fcntl whose argument is 0, or that takes none.
func fcntl(fd, command int) (int, error) {
	result, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), uintptr(command), 0)
	if errno != 0 {
		return 0, errno
	}
	return int(result), nil
}
