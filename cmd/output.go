package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// outputOptions are the -o and --out of a command.
type outputOptions struct {
	format, out string
	// formats are what -o takes. The first of formats is the default.
	formats []string
	// extensions maps an extension of --out, in lower case, to the format that
	// it names without -o.
	extensions map[string]string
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
	err := os.WriteFile(path, data, 0o644)
	if err == nil {
		return nil
	}

	// A PathError would print the path a second time.
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		err = pathErr.Err
	}
	return fmt.Errorf("failed to write %q: %w", path, err)
}

// rejectEmptyOut rejects an --out without a name, as an unset shell variable
// gives, which would print to stdout and leave the file missing.
func rejectEmptyOut(cmd *cobra.Command) error {
	if out := cmd.Flags().Lookup("out"); out.Changed && out.Value.String() == "" {
		return usagef("--out is empty")
	}
	return nil
}
