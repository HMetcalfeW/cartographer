package cmd

import (
	"errors"
	"slices"

	"github.com/spf13/cobra"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	formatMarkdown = "markdown"
)

var (
	diffFormats = []string{formatText, formatJSON, formatMarkdown}
)

type diffOptions struct {
	input       inputOptions
	format, out string
}

func newDiffCmd(global *globalOptions) *cobra.Command {
	opts := &diffOptions{}
	cmd := &cobra.Command{
		Use:   "diff OLD NEW",
		Short: "Show which resources and links a change adds and removes",
		Long: `Show which resources and links a change adds and removes.

OLD and NEW are each a manifest file or a directory of them. One of the two may
be "-" for stdin.

A link is one reason that a resource depends on another. Resources are matched
by namespace, kind and name, so a change inside a resource shows only when it
changes a link.

The exit code is 0 when nothing changed, 1 when something did, and 2 on an
error. --out writes its file whether or not something changed.`,
		Example: `  cartographer diff ./main ./branch
  helm template ./chart | cartographer diff live.yaml -
  cartographer diff old.yaml new.yaml -o markdown --out comment.md`,
		Args: diffArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDiff(cmd, global, opts, args[0], args[1])
		},
	}

	opts.input.addObjectFlags(cmd, "Namespace of objects that name none")
	flags := cmd.Flags()
	flags.StringVarP(&opts.format, "output", "o", formatText, "Output format: text, json or markdown")
	flags.StringVar(&opts.out, "out", "", "File to write the changes to instead of stdout")
	return cmd
}

// diffArgs accepts OLD and NEW.
func diffArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.ExactArgs(2)(cmd, args); err != nil {
		return err
	}
	switch {
	// An unset shell variable must not read as a missing file.
	case args[0] == "":
		return errors.New("OLD is empty")
	case args[1] == "":
		return errors.New("NEW is empty")
	case args[0] == stdinPath && args[1] == stdinPath:
		return errors.New("only one of OLD and NEW can be stdin")
	}
	return nil
}

// runDiff writes the changes, and returns errFound when there are any.
func runDiff(cmd *cobra.Command, global *globalOptions, opts *diffOptions, before, after string) error {
	if err := opts.validate(cmd); err != nil {
		return err
	}
	inputs, err := opts.input.read(cmd, global, before, after)
	if err != nil {
		return err
	}

	d := dependency.Compare(inputs[0].graph(), inputs[1].graph())
	if err := writeOutput(cmd.OutOrStdout(), opts.out, renderDiff(d, opts.format)); err != nil {
		return err
	}
	if !d.Empty() {
		return errFound
	}
	return nil
}

func (o *diffOptions) validate(cmd *cobra.Command) error {
	if err := rejectEmptyOut(cmd); err != nil {
		return err
	}
	if err := o.input.validate(""); err != nil {
		return err
	}
	if !slices.Contains(diffFormats, o.format) {
		return unknownFormat(o.format, diffFormats)
	}
	return nil
}

// rejectEmptyOut rejects an --out without a name, as an unset shell variable
// gives, which would print to stdout and leave the file missing.
func rejectEmptyOut(cmd *cobra.Command) error {
	if out := cmd.Flags().Lookup("out"); out.Changed && out.Value.String() == "" {
		return usagef("--out is empty")
	}
	return nil
}

// renderDiff writes d in one of diffFormats.
func renderDiff(d dependency.Diff, format string) []byte {
	switch format {
	case formatJSON:
		return []byte(d.JSON() + "\n")
	case formatMarkdown:
		return []byte(d.Markdown())
	}
	return []byte(d.Text())
}
