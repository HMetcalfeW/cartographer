package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	outputMode fs.FileMode = 0o644
)

// writeOutput writes data to path, or to stdout when path is empty. The file is
// replaced only once data is complete.
func writeOutput(stdout io.Writer, path string, data []byte) error {
	if path == "" {
		_, err := stdout.Write(data)
		return err
	}
	err := replaceFile(path, data)
	if err == nil {
		return nil
	}

	// These would name the temporary file, which the user did not ask for.
	var (
		pathErr *fs.PathError
		linkErr *os.LinkError
	)
	switch {
	case errors.As(err, &pathErr):
		err = pathErr.Err
	case errors.As(err, &linkErr):
		err = linkErr.Err
	}
	return fmt.Errorf("failed to write %q: %w", path, err)
}

func replaceFile(path string, data []byte) error {
	info, statErr := os.Lstat(path)
	// Renaming over a device, a pipe or a symlink, /dev/stdout among them, would
	// replace it instead of writing to it.
	if statErr == nil && !info.Mode().IsRegular() {
		return os.WriteFile(path, data, outputMode)
	}

	// Next to path, so that the rename stays on one file system.
	dir, err := os.MkdirTemp(filepath.Dir(path), ".cartographer-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	// Unlike os.CreateTemp, this gives a new file the mode that the umask allows.
	temp := filepath.Join(dir, "output")
	if err := os.WriteFile(temp, data, outputMode); err != nil {
		return err
	}
	if statErr == nil {
		if err := os.Chmod(temp, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return os.Rename(temp, path)
}
