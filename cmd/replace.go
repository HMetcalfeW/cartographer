package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// reportFile is what overwrite needs of an open file.
type reportFile interface {
	io.WriterAt
	Truncate(size int64) error
	Sync() error
}

// writeReport writes data to the file at path. A regular file is written in
// place through one handle, so that it keeps its mode, owner, ACLs and other
// names, and gets its content back when the write fails. A killed process can
// leave it incomplete. A descriptor that path names, and the file of stdout or
// stderr, are written through what is open, so that what they hold stays.
func writeReport(path string, data []byte) error {
	if fd, ok := descriptorNamed(path); ok {
		return writeDescriptor(fd, data)
	}
	if stream := streamAt(path); stream != nil {
		_, err := stream.Write(data)
		return err
	}
	// Without O_TRUNC, as what the file holds is read first.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		if err == nil {
			_, err = file.Write(data)
		}
		return cmp.Or(err, file.Close())
	}
	reader, err := os.Open(path)
	if err != nil {
		// Without the old content there is nothing to put back.
		_ = file.Close()
		return os.WriteFile(path, data, 0o644)
	}
	defer func() { _ = reader.Close() }()

	old, err := readSame(reader, info)
	if err == nil {
		err = overwrite(file, old, data)
	}
	return cmp.Or(err, file.Close())
}

// writesThrough reports whether writeReport adds path's report to what an open
// descriptor holds, in place of replacing the content of a file.
func writesThrough(path string) bool {
	_, named := descriptorNamed(path)
	return named || streamAt(path) != nil
}

// streamAt is os.Stdout or os.Stderr when path leads to its file, else nil.
func streamAt(path string) *os.File {
	for _, stream := range []*os.File{os.Stdout, os.Stderr} {
		if isFileOf(stream, path) {
			return stream
		}
	}
	return nil
}

// isFileOf reports whether path leads to the file that stream has open. Only a
// regular file counts: nothing else holds earlier output, and Windows takes
// every device and pipe for the same file.
func isFileOf(stream *os.File, path string) bool {
	info, err := openedInfo(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	held, err := stream.Stat()
	return err == nil && os.SameFile(info, held)
}

// readSame returns the content of reader, which must be the file that written
// describes.
func readSame(reader *os.File, written fs.FileInfo) ([]byte, error) {
	info, err := reader.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(written, info) {
		return nil, errors.New("the file was replaced while it was opened")
	}
	return io.ReadAll(reader)
}

// overwrite makes data the content of file, which holds old. What goes past the
// old end is written first, so that a full disk is found while old is untouched.
func overwrite(file reportFile, old, data []byte) error {
	size := int64(len(old))
	head := data
	if len(data) > len(old) {
		head = data[:len(old)]
		if err := writeSynced(file, data[len(old):], size); err != nil {
			return failed(err, file.Truncate(size))
		}
	}

	_, err := file.WriteAt(head, 0)
	if err == nil && len(data) < len(old) {
		err = file.Truncate(int64(len(data)))
	}
	if err == nil {
		err = file.Sync()
	}
	if err != nil {
		return failed(err, restore(file, old))
	}
	return nil
}

func writeSynced(file reportFile, data []byte, offset int64) error {
	if _, err := file.WriteAt(data, offset); err != nil {
		return err
	}
	return file.Sync()
}

// restore makes old the content of file again. Each step is tried, also after
// one that failed.
func restore(file reportFile, old []byte) error {
	_, err := file.WriteAt(old, 0)
	return cmp.Or(err, file.Truncate(int64(len(old))), file.Sync())
}

// failed is the error of a write that cause ended. restored is nil when the file
// holds its old content again.
func failed(cause, restored error) error {
	if restored == nil {
		return cause
	}
	// writeOutput names the file, and could not take the paths out of both.
	return fmt.Errorf("%w; the file is now incomplete, as restoring it failed: %w",
		withoutPath(cause), withoutPath(restored))
}
