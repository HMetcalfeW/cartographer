//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// noDescriptor is a number that no test has a descriptor open for.
const noDescriptor = 200

// givenDescriptor opens path without close-on-exec, as a descriptor that a shell
// passes on is.
func givenDescriptor(t *testing.T, path string, flag int) int {
	t.Helper()
	fd, err := syscall.Open(path, flag, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Close(fd) })
	return fd
}

func writeFD(t *testing.T, fd int, content string) {
	t.Helper()
	_, err := syscall.Write(fd, []byte(content))
	require.NoError(t, err)
}

// hasProc reports whether the system names descriptors below /proc too.
func hasProc() bool {
	_, err := os.Stat("/proc/self/fd")
	return err == nil
}

// symlink returns a new link to target, in a folder of its own.
func symlink(t *testing.T, target string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(target, link))
	return link
}

func TestDescriptorNamed(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "fd"), 0o700))
	writeFile(t, filepath.Join(dir, "fd", "3"), "a file")
	loop := filepath.Join(dir, "loop")
	require.NoError(t, os.Symlink("loop", loop))
	// Two links, the first relative.
	require.NoError(t, os.Symlink("second", filepath.Join(dir, "first")))
	require.NoError(t, os.Symlink("/dev/stderr", filepath.Join(dir, "second")))

	named := map[string]int{
		"/dev/stdin":                 0,
		"/dev/stdout":                1,
		"/dev/stderr":                2,
		"/dev/fd/0":                  0,
		"/dev/fd/7":                  7,
		"/dev/fd/007":                7,
		"/dev/fd/200":                noDescriptor,
		symlink(t, "/dev/fd/9"):      9,
		filepath.Join(dir, "first"):  2,
		symlink(t, "/dev/stdout"):    1,
		"/dev/../dev/fd/4":           4,
		symlink(t, "/dev/fd") + "/5": 5,
	}
	if hasProc() {
		named["/proc/self/fd/4"] = 4
		named[fmt.Sprintf("/proc/%d/fd/4", os.Getpid())] = 4
		named[symlink(t, "/proc/self/fd/6")] = 6
	}
	for path, want := range named {
		t.Run(path, func(t *testing.T) {
			fd, ok := descriptorNamed(path)

			assert.True(t, ok)
			assert.Equal(t, want, fd)
		})
	}

	others := []string{
		"", "3", os.DevNull, "/dev/fd", "/dev/fd/", "/dev/fd/x", "/dev/fd/-1", "/dev/fd/+1",
		filepath.Join(dir, "fd", "3"), filepath.Join(dir, "absent", "3"), loop, symlink(t, filepath.Join(dir, "fd", "3")),
	}
	if !hasProc() {
		others = append(others, "/proc/self/fd/4")
	}
	for _, path := range others {
		t.Run("not "+path, func(t *testing.T) {
			_, ok := descriptorNamed(path)

			assert.False(t, ok)
		})
	}
}

func TestWriteOutput_Descriptor(t *testing.T) {
	const old = "0123456789"
	log := func(t *testing.T) string {
		t.Helper()
		return tempFile(t, "log-*", old)
	}
	through := func(fd int) string { return fmt.Sprintf("/dev/fd/%d", fd) }

	t.Run("at its position, which moves, and nothing is cut off", func(t *testing.T) {
		path := log(t)
		fd := givenDescriptor(t, path, syscall.O_WRONLY)
		writeFD(t, fd, "AB")

		require.NoError(t, writeOutput(nil, through(fd), []byte("graph")))
		writeFD(t, fd, "C")

		assertContent(t, path, "ABgraphC89")
	})

	for name, flag := range map[string]int{
		"append":            syscall.O_WRONLY | syscall.O_APPEND,
		"read-write append": syscall.O_RDWR | syscall.O_APPEND,
	} {
		t.Run(name+" at position 0 keeps what is there", func(t *testing.T) {
			path := log(t)
			fd := givenDescriptor(t, path, flag)

			require.NoError(t, writeOutput(nil, through(fd), []byte("graph")))

			assertContent(t, path, old+"graph")
		})
	}

	t.Run("through a link", func(t *testing.T) {
		path := log(t)
		fd := givenDescriptor(t, path, syscall.O_WRONLY|syscall.O_APPEND)

		require.NoError(t, writeOutput(nil, symlink(t, through(fd)), []byte("graph")))

		assertContent(t, path, old+"graph")
	})

	t.Run("below /proc", func(t *testing.T) {
		if !hasProc() {
			t.Skip("no /proc/self/fd here")
		}
		path := log(t)
		fd := givenDescriptor(t, path, syscall.O_WRONLY)
		writeFD(t, fd, "AB")

		require.NoError(t, writeOutput(nil, fmt.Sprintf("/proc/self/fd/%d", fd), []byte("graph")))

		assertContent(t, path, "ABgraph789")
	})

	t.Run("a pipe", func(t *testing.T) {
		reader, writer, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = reader.Close(), writer.Close() })
		// A duplicate is not close-on-exec.
		fd, err := syscall.Dup(int(writer.Fd()))
		require.NoError(t, err)

		require.NoError(t, writeOutput(nil, through(fd), []byte("graph")))

		// The end of the pipe shows that no copy of fd stayed open.
		require.NoError(t, syscall.Close(fd))
		require.NoError(t, writer.Close())
		data, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, "graph", string(data))
	})

	t.Run("open for reading only", func(t *testing.T) {
		path := log(t)
		out := through(givenDescriptor(t, path, syscall.O_RDONLY))

		err := writeOutput(nil, out, []byte("graph"))

		require.EqualError(t, err, fmt.Sprintf("failed to write %q: bad file descriptor", out))
		assertContent(t, path, old)
	})

	t.Run("one that this process opened", func(t *testing.T) {
		path := log(t)
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		require.NoError(t, err)
		t.Cleanup(func() { _ = file.Close() })
		out := through(int(file.Fd()))

		err = writeOutput(nil, out, []byte("graph"))

		require.EqualError(t, err, fmt.Sprintf("failed to write %q: descriptor %d was not given to cartographer",
			out, file.Fd()))
		assertContent(t, path, old)
	})

	t.Run("one that is not open", func(t *testing.T) {
		out := through(noDescriptor)

		err := writeOutput(nil, out, []byte("graph"))

		require.EqualError(t, err, fmt.Sprintf("failed to write %q: descriptor 200 was not given to cartographer", out))
	})
}

// The descriptors of a process are its own, so only a child can be given some.
func TestMain_OutToAGivenDescriptor(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "cartographer")
	built, err := exec.Command("go", "build", "-o", binary, "github.com/HMetcalfeW/cartographer").CombinedOutput()
	require.NoError(t, err, string(built))
	isolateEnv(t)
	// exitCode runs cmd and returns its exit code and what went to stderr.
	exitCode := func(t *testing.T, cmd *exec.Cmd) (int, string) {
		t.Helper()
		var stderr strings.Builder
		if cmd.Stderr == nil {
			cmd.Stderr = &stderr
		}
		err := cmd.Run()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return exit.ExitCode(), stderr.String()
		}
		require.NoError(t, err)
		return exitOK, stderr.String()
	}
	open := func(t *testing.T, path string, flag int) *os.File {
		t.Helper()
		file, err := os.OpenFile(path, flag, 0)
		require.NoError(t, err)
		t.Cleanup(func() { _ = file.Close() })
		return file
	}
	input := writeTestInput(t, brokenShop)
	report, err := exec.Command(binary, "check", input).Output()
	require.ErrorContains(t, err, "exit status 1")

	// As `>&3` does: from the position of the descriptor, over what follows it.
	t.Run("at position 0 nothing is cut off", func(t *testing.T) {
		rest := "the rest stays\n"
		path := tempFile(t, "log-*", strings.Repeat("x", len(report))+rest)
		cmd := exec.Command(binary, "check", input, "--out", "/dev/fd/3")
		cmd.ExtraFiles = []*os.File{open(t, path, os.O_RDWR)}

		code, stderr := exitCode(t, cmd)

		require.Equal(t, exitFound, code, stderr)
		assertContent(t, path, string(report)+rest)
	})

	t.Run("a pipe", func(t *testing.T) {
		reader, writer, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = reader.Close(), writer.Close() })
		cmd := exec.Command(binary, "check", input, "--out", "/dev/fd/3")
		cmd.ExtraFiles = []*os.File{writer}

		code, stderr := exitCode(t, cmd)

		require.Equal(t, exitFound, code, stderr)
		require.NoError(t, writer.Close())
		data, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, string(report), string(data))
	})

	t.Run("one that was not given", func(t *testing.T) {
		out := fmt.Sprintf("/dev/fd/%d", noDescriptor)

		code, stderr := exitCode(t, exec.Command(binary, "check", input, "--out", out))

		assert.Equal(t, exitError, code)
		assert.Contains(t, stderr, "descriptor 200 was not given to cartographer")
	})

	t.Run("stdin that is open for reading only", func(t *testing.T) {
		data := writeTestInput(t, "kept\n")
		cmd := exec.Command(binary, "check", input, "--out", "/dev/stdin")
		cmd.Stdin = open(t, data, os.O_RDONLY)

		code, stderr := exitCode(t, cmd)

		assert.Equal(t, exitError, code)
		assert.Contains(t, stderr, `failed to write "/dev/stdin": bad file descriptor`)
		assertContent(t, data, "kept\n")
	})

	commands := map[string]func(read string) []string{
		"analyze":  func(read string) []string { return []string{"analyze", read, "-o", "tree"} },
		"check":    func(read string) []string { return []string{"check", read} },
		"diff OLD": func(read string) []string { return []string{"diff", read, input} },
		"diff NEW": func(read string) []string { return []string{"diff", input, read} },
	}
	modes := map[string]int{
		"read-write":        os.O_RDWR,
		"read-write append": os.O_RDWR | os.O_APPEND,
		"append":            os.O_WRONLY | os.O_APPEND,
	}
	for name, args := range commands {
		for mode, flag := range modes {
			for _, out := range []string{"/dev/fd/3", symlink(t, "/dev/fd/3")} {
				t.Run(fmt.Sprintf("%s refuses the input on %s %s", name, mode, filepath.Base(out)), func(t *testing.T) {
					read := writeTestInput(t, multiResourceYAML)
					cmd := exec.Command(binary, append(args(read), "--out", out)...)
					cmd.ExtraFiles = []*os.File{open(t, read, flag)}

					code, stderr := exitCode(t, cmd)

					assert.Equal(t, exitError, code)
					assert.Contains(t, stderr, refusedOut(out))
					assertContent(t, read, multiResourceYAML)
				})
			}
		}
	}

	// A baseline that is refreshed through a descriptor would hold two reports.
	baseline, err := exec.Command(binary, "check", input, "-o", "json").Output()
	require.ErrorContains(t, err, "exit status 1")
	redirects := []struct {
		name   string
		out    string // the baseline itself when empty
		attach func(cmd *exec.Cmd, file *os.File)
		// told reports whether stderr can carry the message.
		told bool
	}{
		{name: "stdout", attach: func(cmd *exec.Cmd, file *os.File) { cmd.Stdout = file }, told: true},
		{name: "stderr", attach: func(cmd *exec.Cmd, file *os.File) { cmd.Stderr = file }},
		{name: "stdout and stderr", attach: func(cmd *exec.Cmd, file *os.File) { cmd.Stdout, cmd.Stderr = file, file }},
		{name: "/dev/stdout", out: "/dev/stdout", attach: func(cmd *exec.Cmd, file *os.File) { cmd.Stdout = file }, told: true},
		{name: "/dev/fd/3", out: "/dev/fd/3", attach: func(cmd *exec.Cmd, file *os.File) {
			cmd.ExtraFiles = []*os.File{file}
		}, told: true},
	}
	for _, tt := range redirects {
		for mode, flag := range modes {
			t.Run("the baseline on "+tt.name+" "+mode, func(t *testing.T) {
				file := tempFile(t, "baseline-*.json", string(baseline))
				out := tt.out
				if out == "" {
					out = file
				}
				cmd := exec.Command(binary, "check", input, "--baseline", file, "-o", "json", "--out", out)
				tt.attach(cmd, open(t, file, flag))

				code, stderr := exitCode(t, cmd)

				assert.Equal(t, exitError, code)
				if tt.told {
					assert.Contains(t, stderr, fmt.Sprintf("--out %q is the baseline", out))
				}
				assertContent(t, file, string(baseline))
			})
		}
	}

	t.Run("the message goes to stdout when stderr is the baseline", func(t *testing.T) {
		file := tempFile(t, "baseline-*.json", string(baseline))
		cmd := exec.Command(binary, "check", input, "--baseline", file, "--out", file)
		cmd.Stderr = open(t, file, os.O_WRONLY|os.O_APPEND)
		var stdout strings.Builder
		cmd.Stdout = &stdout

		code, _ := exitCode(t, cmd)

		assert.Equal(t, exitError, code)
		assert.Contains(t, stdout.String(), "is the baseline")
		assertContent(t, file, string(baseline))
	})

	t.Run("the baseline with stdout elsewhere is refreshed", func(t *testing.T) {
		file := tempFile(t, "baseline-*.json", string(baseline))
		log := tempFile(t, "log-*", "")
		cmd := exec.Command(binary, "check", input, "--baseline", file, "-o", "json", "--out", file)
		cmd.Stdout = open(t, log, os.O_WRONLY|os.O_APPEND)

		code, stderr := exitCode(t, cmd)

		require.Equal(t, exitOK, code, stderr)
		code, stderr = exitCode(t, exec.Command(binary, "check", input, "--baseline", file))
		assert.Equal(t, exitOK, code, stderr)
		assertContent(t, log, "")
	})
}
