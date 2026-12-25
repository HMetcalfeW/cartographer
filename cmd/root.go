// Package cmd is the cartographer command line.
package cmd

import (
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HMetcalfeW/cartographer/cmd/version"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	exitOK = iota
	// exitFound is a command's negative answer, not a failure to give one.
	exitFound
	exitError
)

var (
	// errFound is what a command returns for exitFound. Nothing is printed for it.
	errFound = errors.New("found")
	// needValue are the flags, of any command, that may not be given empty.
	needValue = []string{"out", "config", "context", "namespace"}
)

// usageError marks a mistake in the command line that only a command can see.
type usageError struct{ error }

func usagef(format string, args ...any) error {
	return usageError{fmt.Errorf(format, args...)}
}

type globalOptions struct {
	config  string
	quiet   bool
	verbose bool
	// logLevel is what quiet and verbose ask of the logger.
	logLevel slog.LevelVar
	// parsed is set once cobra has accepted the command line, so an error from
	// before then is a usage error.
	parsed bool
}

// Main runs cartographer with args, which leave out the program name, and
// returns its exit code. It borrows slog's default logger while it runs, so
// calls must not overlap.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	root, opts := newRootCmd()
	defer borrowLogger(stderr, &opts.logLevel)()

	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	// cobra reads os.Args in place of a nil slice.
	root.SetArgs(append([]string{}, args...))
	return runTree(root, opts)
}

// runTree runs root and turns its result into an exit code.
func runTree(root *cobra.Command, opts *globalOptions) int {
	ran, err := root.ExecuteC()
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, errFound):
		return exitFound
	}

	stderr := root.ErrOrStderr()
	_, _ = fmt.Fprintf(stderr, "Error: %s\n", errorText(err))
	var usage usageError
	if !opts.parsed || errors.As(err, &usage) {
		_, _ = fmt.Fprintf(stderr, "Run '%s --help' for usage.\n", ran.CommandPath())
	}
	return exitError
}

// errorText is the message of err with control characters escaped, as it can
// hold paths and other text from outside. Line breaks and the tabs that start a
// line stay, because some messages are laid out with them.
func errorText(err error) string {
	lines := strings.Split(err.Error(), "\n")
	for i, line := range lines {
		text := strings.TrimLeft(line, "\t")
		lines[i] = line[:len(line)-len(text)] + dependency.PrintableText(text)
	}
	return strings.Join(lines, "\n")
}

// borrowLogger makes slog's default logger write to w, showing warnings and
// worse until level says otherwise, and returns a function that puts it back.
func borrowLogger(w io.Writer, level *slog.LevelVar) (restore func()) {
	// SetDefault also points the log package at the handler and clears its
	// flags, and setting the old default again undoes neither.
	logger, out, flags := slog.Default(), log.Writer(), log.Flags()

	level.Set(slog.LevelWarn)
	slog.SetDefault(slog.New(slog.NewTextHandler(printableLines{w}, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: withoutTime,
	})))

	return func() {
		slog.SetDefault(logger)
		log.SetOutput(out)
		log.SetFlags(flags)
	}
}

func withoutTime(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return a
}

// printableLines escapes what slog's text handler leaves raw: it does not count
// DEL as a reason to quote a string. The handler writes one record per call.
type printableLines struct{ w io.Writer }

func (p printableLines) Write(line []byte) (int, error) {
	text := dependency.PrintableText(strings.TrimSuffix(string(line), "\n"))
	if _, err := io.WriteString(p.w, text+"\n"); err != nil {
		return 0, err
	}
	return len(line), nil
}

// rejectEmptyFlags rejects a flag that was given an empty value, as an unset
// shell variable gives. It would count as left out: the report of --out would go
// to stdout, and --context would read the current context.
func rejectEmptyFlags(cmd *cobra.Command) error {
	for _, name := range needValue {
		flag := cmd.Flags().Lookup(name)
		if flag == nil || !flag.Changed {
			continue
		}
		value := flag.Value.String()
		// pflag keeps the = of -n=$NS, so an unset variable gives "=" there.
		if value == "" || (name == "namespace" && value == "=") {
			return usagef("--%s is empty", name)
		}
	}
	return nil
}

func newRootCmd() (*cobra.Command, *globalOptions) {
	opts := &globalOptions{}
	root := &cobra.Command{
		Use:   "cartographer",
		Short: "Visualize dependencies between Kubernetes resources",
		Example: `  cartographer analyze manifests.yaml
  helm template ./chart | cartographer analyze -
  helm template ./chart | cartographer check -
  cartographer why Secret/db-creds --file ./manifests
  cartographer diff ./main ./branch`,
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			opts.parsed = true
			switch {
			case opts.quiet && opts.verbose:
				return usagef("--quiet and --verbose cannot be used together")
			case opts.quiet:
				opts.logLevel.Set(slog.LevelError)
			case opts.verbose:
				opts.logLevel.Set(slog.LevelDebug)
			}
			return rejectEmptyFlags(cmd)
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}

	flags := root.PersistentFlags()
	flags.StringVar(&opts.config, "config", "", "config file (default: ./.cartographer.yaml or $HOME/.cartographer.yaml)")
	flags.BoolVarP(&opts.quiet, "quiet", "q", false, "print errors only")
	flags.BoolVarP(&opts.verbose, "verbose", "v", false, "print debug messages")

	root.AddCommand(newAnalyzeCmd(opts), newCheckCmd(opts), newWhyCmd(opts), newDiffCmd(opts), version.NewCommand())
	return root, opts
}
