package cmd

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	formatText = "text"
	formatJSON = "json"
)

type checkOptions struct {
	input                 inputOptions
	assumeExists          []string
	baseline, format, out string
}

func newCheckCmd(global *globalOptions) *cobra.Command {
	opts := &checkOptions{}
	cmd := &cobra.Command{
		Use:   "check [PATH | -]",
		Short: "Find references to objects that the input lacks",
		Long: `Find references to objects that the input lacks.

PATH is a manifest file or a directory of them. Without it, or with "-", the
manifests are read from stdin.

Some references are skipped, such as optional ones and those that point
outside the input. To skip a target of one object, annotate that object:
  cartographer/ignore-missing: "Secret/api-tls: made by cert-manager"

The exit code is 0 when nothing is missing, 1 when something is, and 2 on an
error.`,
		Example: `  cartographer check ./manifests
  helm template ./chart | cartographer check -

  # Accept what is missing today, then fail only on what is new.
  cartographer check ./manifests -o json --out baseline.json
  cartographer check ./manifests --baseline baseline.json`,
		Args: pathArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := ""
			if len(args) > 0 {
				path = args[0]
			}
			return runCheck(cmd, global, opts, path)
		},
	}

	opts.input.addFlags(cmd)
	flags := cmd.Flags()
	// Not a StringSlice, which drops what follows a line break.
	flags.StringArrayVar(&opts.assumeExists, "assume-exists", nil,
		"[namespace/]Kind/name globs of objects to treat as present; repeatable")
	flags.StringVar(&opts.baseline, "baseline", "", "Earlier JSON report whose findings are not reported again")
	flags.StringVarP(&opts.format, "output", "o", formatText, "Report format: text or json")
	flags.StringVar(&opts.out, "out", "", "File to write the report to instead of stdout")
	return cmd
}

// runCheck writes the report, and returns errFound when it has findings.
func runCheck(cmd *cobra.Command, global *globalOptions, opts *checkOptions, path string) error {
	assume, err := opts.validate(path)
	if err != nil {
		return err
	}
	cfg, err := loadConfig(global.config)
	if err != nil {
		return err
	}
	// Before the input, so that a bad file does not wait for a cluster. An empty
	// name, as from an unset variable, is an error rather than no baseline.
	var baseline []check.Finding
	if cmd.Flags().Changed("baseline") {
		if baseline, err = readBaseline(opts.baseline); err != nil {
			return err
		}
	}
	in, err := opts.input.load(cmd.Context(), cfg, cmd.InOrStdin(), path)
	if in != nil && !global.quiet {
		printNotices(cmd.ErrOrStderr(), in.notices)
	}
	if err != nil {
		return err
	}

	g := in.fullGraph()
	report := check.Run(g, check.Options{
		Excluded:     func(r dependency.Ref) bool { return in.excluded(g, r) },
		Read:         readKinds(in.listed),
		AssumeExists: assume,
		Baseline:     baseline,
	})
	if !global.quiet {
		printNotices(cmd.ErrOrStderr(), report.Warnings)
	}

	data := report.Text()
	if opts.format == formatJSON {
		data = report.JSON()
	}
	if err := writeOutput(cmd.OutOrStdout(), opts.out, []byte(data)); err != nil {
		return err
	}
	if len(report.Findings) > 0 {
		return errFound
	}
	return nil
}

// validate rejects wrong flags and returns the patterns of --assume-exists.
func (o *checkOptions) validate(path string) ([]dependency.Pattern, error) {
	if err := o.input.validate(path); err != nil {
		return nil, err
	}
	patterns, err := parsePatterns(splitList(o.assumeExists))
	if err != nil {
		return nil, usagef("--assume-exists: %w", err)
	}
	switch {
	case o.format != formatText && o.format != formatJSON:
		return nil, usagef("unknown output format: %s", o.format)
	case o.baseline == stdinPath:
		return nil, usagef("--baseline takes a file, not stdin")
	}
	return patterns, nil
}

// splitList splits each value at commas and line breaks.
func splitList(values []string) []string {
	separator := func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }
	var entries []string
	for _, value := range values {
		for _, entry := range strings.FieldsFunc(value, separator) {
			if entry = strings.TrimSpace(entry); entry != "" {
				entries = append(entries, entry)
			}
		}
	}
	return entries
}

func readBaseline(path string) ([]check.Finding, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open baseline: %w", err)
	}
	defer func() { _ = file.Close() }()

	known, err := check.ReadBaseline(file)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", path, err)
	}
	return known, nil
}

// readKinds is check.Options.Read for a run that listed these kinds. It is nil
// for files, where every kind was read.
func readKinds(listed []schema.GroupKind) func(schema.GroupKind) bool {
	if listed == nil {
		return nil
	}
	return func(target schema.GroupKind) bool {
		// A reference may give no API group, or an old one, for a built-in kind.
		// The test for a built-in group is that of dependency.Ref.ID.
		anyGroup := !strings.Contains(target.Group, ".") || strings.HasSuffix(target.Group, ".k8s.io")
		return slices.ContainsFunc(listed, func(gk schema.GroupKind) bool {
			return gk.Kind == target.Kind && (anyGroup || gk.Group == target.Group)
		})
	}
}
