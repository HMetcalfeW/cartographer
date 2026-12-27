package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

// outputOptions are the -o and --out of a command.
type outputOptions struct {
	format, out string
	// formats are what -o takes. The first of formats is the default.
	formats []string
	// extensions maps an extension of --out, in lower case, to the format that
	// it names without -o.
	extensions map[string]string
	// reportKeys are the top-level keys of the command's JSON report.
	reportKeys []string
}

// addFlags adds -o and --out.
func (o *outputOptions) addFlags(cmd *cobra.Command, formatUsage, outUsage string) {
	fs := cmd.Flags()
	fs.StringVarP(&o.format, "output", "o", "", formatUsage)
	fs.StringVar(&o.out, "out", "", outUsage)
}

// resolve settles the format: the format of -o, else the format that the
// extension of --out names, else the first of formats.
func (o *outputOptions) resolve(cmd *cobra.Command) error {
	switch {
	case !cmd.Flags().Changed("output"):
		o.format = cmp.Or(o.implied(), o.formats[0])
	case !slices.Contains(o.formats, o.format):
		return unknownFormat(o.format, o.formats)
	}
	return nil
}

// implied is the format that the extension of --out names, or empty.
func (o *outputOptions) implied() string {
	return o.extensions[strings.ToLower(filepath.Ext(o.out))]
}

// writes reports whether --out is the file at path.
func (o *outputOptions) writes(path string) bool {
	if o.out == "" || o.out == stdinPath {
		return false
	}
	out, err := openedInfo(o.out)
	if err != nil || !out.Mode().IsRegular() {
		return false
	}
	info, err := openedInfo(path)
	return err == nil && os.SameFile(out, info)
}

// checkNotRead rejects an --out that is a file that the run read for inputs, or
// a kustomization file, as writing there would lose it. Only a regular file with
// content counts, so that /dev/stdin and /dev/stdout go on working. Of the files
// in a folder that held no object, an earlier report may be written over, so that
// a report can stay in the folder that it is about.
func (o *outputOptions) checkNotRead(stdin io.Reader, inputs ...*input) error {
	if o.out == "" || o.out == stdinPath {
		return nil
	}
	target, err := openedInfo(o.out)
	if err != nil || !target.Mode().IsRegular() || target.Size() == 0 {
		return nil
	}
	if wasRead(target, stdin, inputs) {
		return o.refuseRead()
	}
	if isKustomization(o.out) {
		return usagef("--out %q is a kustomization file", o.out)
	}
	for _, in := range inputs {
		for _, path := range in.files {
			if info, err := os.Stat(path); err != nil || !info.IsDir() {
				continue
			}
			if err := o.checkFolder(target, path); err != nil {
				return err
			}
		}
	}
	return nil
}

func (o *outputOptions) refuseRead() error {
	return usagef("--out %q is a file that this run reads", o.out)
}

// wasRead reports whether target is one of the files of inputs that are named,
// or that hold an object.
func wasRead(target fs.FileInfo, stdin io.Reader, inputs []*input) bool {
	// Many objects share a file.
	seen := make(map[string]bool)
	for _, in := range inputs {
		for _, file := range in.readFiles() {
			if seen[file] {
				continue
			}
			seen[file] = true
			info, err := readInfo(stdin, file)
			if err == nil && os.SameFile(target, info) {
				return true
			}
		}
	}
	return false
}

// checkFolder rejects target when it is a file of the folder dir, which held no
// object, that is not an earlier report.
func (o *outputOptions) checkFolder(target fs.FileInfo, dir string) error {
	files, err := parser.ManifestFiles(dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		if info, err := openedInfo(file); err == nil && os.SameFile(target, info) && !o.isReport(file) {
			return o.refuseRead()
		}
	}
	return nil
}

// isReport reports whether file is a JSON report of this command. Its keys tell:
// other documents, such as image manifests, have a schemaVersion too.
func (o *outputOptions) isReport(file string) bool {
	data, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	var report map[string]json.RawMessage
	if json.Unmarshal(data, &report) != nil || len(report) != len(o.reportKeys) {
		return false
	}
	return !slices.ContainsFunc(o.reportKeys, func(key string) bool {
		_, ok := report[key]
		return !ok
	})
}

// isKustomization reports whether path, or what it links to, has a name that
// Kustomize reads.
func isKustomization(path string) bool {
	paths := []string{path}
	if target, err := filepath.EvalSymlinks(path); err == nil {
		paths = append(paths, target)
	}
	return slices.ContainsFunc(paths, func(path string) bool {
		base := filepath.Base(path)
		return slices.ContainsFunc([]string{"kustomization.yaml", "kustomization.yml", "kustomization"},
			func(name string) bool { return strings.EqualFold(base, name) })
	})
}

// readFiles names the files that were read for in, "" standing for stdin.
func (in *input) readFiles() []string {
	files := slices.Clone(in.files)
	for _, source := range in.sources {
		files = append(files, source.File)
	}
	return files
}

// readInfo identifies a file of readFiles.
func readInfo(stdin io.Reader, file string) (fs.FileInfo, error) {
	if file != "" {
		return openedInfo(file)
	}
	if opened, ok := stdin.(interface{ Stat() (fs.FileInfo, error) }); ok {
		return opened.Stat()
	}
	return nil, errors.ErrUnsupported
}

// openedInfo is os.Stat of path, taken from the opened file when that is a
// regular one: on macOS only this identifies what is redirected to /dev/stdin.
func openedInfo(path string) (fs.FileInfo, error) {
	info, err := os.Stat(path)
	// Opening a named pipe would wait for a writer.
	if err != nil || !info.Mode().IsRegular() {
		return info, err
	}
	file, err := os.Open(path)
	if err != nil {
		// It may be writable only, and opening it so leaves its content alone.
		file, err = os.OpenFile(path, os.O_WRONLY, 0)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return file.Stat()
}

func unknownFormat(format string, known []string) error {
	last := len(known) - 1
	return usagef("unknown output format %q: use %s or %s", format, strings.Join(known[:last], ", "), known[last])
}

// writeOutput writes data to path, or to stdout when path is empty or "-", which
// stands for stdin as a PATH. A file is written in place, so that a bind mount
// or a directory that takes no new files can still receive it.
func writeOutput(stdout io.Writer, path string, data []byte) error {
	if path == "" || path == stdinPath {
		_, err := stdout.Write(data)
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("failed to write %q: %w", path, withoutPath(err))
	}
	return nil
}
