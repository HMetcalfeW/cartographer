package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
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
// leave it incomplete. The file of stdout or stderr is written through that
// stream, so that what it holds stays.
func writeReport(path string, data []byte) error {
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
	if pastStart(file) {
		_ = file.Close()
		return os.WriteFile(path, data, 0o644)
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
	if err == nil {
		// Where /dev/fd/N duplicated a descriptor, what is written through that
		// next follows the report.
		_, err = file.Seek(int64(len(data)), io.SeekStart)
	}
	return cmp.Or(err, file.Close())
}

// streamAt is os.Stdout or os.Stderr when path leads to its file, else nil. Only
// a regular file counts: nothing else holds earlier output, and Windows takes
// every device and pipe for the same file.
func streamAt(path string) *os.File {
	info, err := openedInfo(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	for _, stream := range []*os.File{os.Stdout, os.Stderr} {
		if held, err := stream.Stat(); err == nil && os.SameFile(info, held) {
			return stream
		}
	}
	return nil
}

// pastStart reports whether file was opened past its start, as after /dev/fd/N
// duplicated a descriptor that was written through, which macOS does. Writing in
// place starts at 0, over that.
func pastStart(file *os.File) bool {
	offset, err := file.Seek(0, io.SeekCurrent)
	return err != nil || offset != 0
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
	// Not from the offset, which a handle on /dev/stdout may share with others.
	return io.ReadAll(io.NewSectionReader(reader, 0, math.MaxInt64))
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
