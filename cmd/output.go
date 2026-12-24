package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/spf13/cobra"
)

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
