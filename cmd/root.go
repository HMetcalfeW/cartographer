// Package cmd is the cartographer command line.
package cmd

import (
	"errors"
	"fmt"
	"io"
	"strings"

	log "github.com/sirupsen/logrus"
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
	// parsed is set once cobra has accepted the command line, so an error from
	// before then is a usage error.
	parsed bool
}

// Main runs cartographer with args, which leave out the program name, and
// returns its exit code. It borrows the logrus standard logger while it runs,
// so calls must not overlap.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	defer borrowLogger(stderr)()

	root, opts := newRootCmd()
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

// borrowLogger points the standard logger at w, showing warnings and worse, and
// returns a function that puts it back.
func borrowLogger(w io.Writer) (restore func()) {
	logger := log.StandardLogger()
	out, formatter, level := logger.Out, logger.Formatter, logger.GetLevel()

	logger.SetOutput(w)
	logger.SetFormatter(&log.TextFormatter{FullTimestamp: true})
	logger.SetLevel(log.WarnLevel)

	return func() {
		logger.SetOutput(out)
		logger.SetFormatter(formatter)
		logger.SetLevel(level)
	}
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
		PersistentPreRunE: func(*cobra.Command, []string) error {
			opts.parsed = true
			switch {
			case opts.quiet && opts.verbose:
				return usagef("--quiet and --verbose cannot be used together")
			case opts.quiet:
				log.SetLevel(log.ErrorLevel)
			case opts.verbose:
				log.SetLevel(log.DebugLevel)
			}
			return nil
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
