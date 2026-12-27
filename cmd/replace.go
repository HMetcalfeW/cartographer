package cmd

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// maxLinks is how many links in a row are followed, which is as many as Linux
// follows.
const maxLinks = 40

// writeReport writes data to the file at path. A regular file is replaced whole
// where it can be, so that a write that fails leaves what it held. Where it
// cannot be, or would change the file's owner, it is written to as it is, as is
// anything that is not a regular file.
func writeReport(path string, data []byte) error {
	inPlace := func() error { return os.WriteFile(path, data, 0o644) }
	target, ok := followLinks(path)
	if !ok {
		return inPlace()
	}
	old, err := os.Stat(target)
	if err != nil || !old.Mode().IsRegular() {
		return inPlace()
	}
	if named, err := os.Stat(path); err != nil || !os.SameFile(named, old) {
		return inPlace()
	}
	// A rename would replace even a file that cannot be written to.
	file, err := os.OpenFile(target, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_ = file.Close()

	temp, err := os.CreateTemp(filepath.Dir(target), ".cartographer-*")
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
		return inPlace()
	}
	if err != nil {
		return err
	}
	// After the rename there is nothing by this name.
	defer func() { _ = os.Remove(temp.Name()) }()

	info, err := temp.Stat()
	if err != nil || !sameOwner(old, info) {
		_ = temp.Close()
		return inPlace()
	}
	_, err = temp.Write(data)
	if err := cmp.Or(err, temp.Sync(), temp.Close()); err != nil {
		return err
	}
	if os.Chmod(temp.Name(), old.Mode()) == nil && os.Rename(temp.Name(), target) == nil {
		return nil
	}
	// The copy would take room that writing in place may need.
	_ = os.Remove(temp.Name())
	return inPlace()
}

// followLinks returns the file that path leads to through the links in its last
// element. It does not clean a path, which would change what a ".." after a link
// means. ok is false when there is no such file, and for what leads through /dev
// or /proc, where a name such as /dev/stdout stands for a file that is open.
func followLinks(path string) (string, bool) {
	for range maxLinks {
		dir, base := filepath.Split(path)
		dir, err := filepath.EvalSymlinks(cmp.Or(dir, "."))
		if err != nil {
			return "", false
		}
		file := filepath.Join(dir, base)
		abs, err := filepath.Abs(file)
		if err != nil {
			return "", false
		}
		if slash := filepath.ToSlash(abs); strings.HasPrefix(slash, "/dev/") || strings.HasPrefix(slash, "/proc/") {
			return "", false
		}
		info, err := os.Lstat(file)
		if err != nil {
			return "", false
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			return file, true
		}
		to, err := os.Readlink(file)
		if err != nil {
			return "", false
		}
		if !filepath.IsAbs(to) {
			// Not Join, which cleans.
			to = dir + string(filepath.Separator) + to
		}
		path = to
	}
	return "", false
}
