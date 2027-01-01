// Package cmd is the cartographer command line.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/klog/v2"

	"github.com/HMetcalfeW/cartographer/cmd/version"
	"github.com/HMetcalfeW/cartographer/internal/printable"
)

const (
	exitOK = iota
	// exitFound is a command's negative answer, not a failure to give one.
	exitFound
	exitError
)

const (
	// pluginName is how a binary named as a kubectl plugin is run.
	pluginName = "kubectl cartographer"
)

var (
	// errFound is what a command returns for exitFound. Nothing is printed for it.
	errFound = errors.New("found")
	// needValue are the flags, of any command, that may not be given empty.
	needValue = []string{"out", "config", "context", "namespace"}
	// bareCommand is cartographer run by name in a help text, and not as part of
	// a file name or an annotation. It takes in a kubectl before it, which cobra
	// writes itself where it uses the display name.
	bareCommand = regexp.MustCompile(`(^|[\s(])(?:kubectl )?cartographer `)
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
	// unknownName is left by the help of completion, which cannot return it.
	unknownName error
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
	// kubectl runs a plugin from a file that is named after it.
	plugin := strings.HasPrefix(filepath.Base(os.Args[0]), "kubectl-")
	if plugin {
		asPlugin(root)
	}
	// cobra looks for the command before it defines --help, and until then
	// takes the analyze of "-h analyze" for the value of -h.
	root.InitDefaultHelpFlag()
	rejectUnknownNames(root, opts)
	ran, err := root.ExecuteC()
	if err == nil {
		err = opts.unknownName
	}
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, errFound):
		return exitFound
	}

	stderr := root.ErrOrStderr()
	message := errorText(err)
	if plugin {
		// The hints of pkg/parser pipe into cartographer.
		message = strings.ReplaceAll(message, "| cartographer ", "| "+pluginName+" ")
	}
	_, _ = fmt.Fprintf(stderr, "Error: %s\n", message)
	var usage usageError
	if ran != nil && (!opts.parsed || errors.As(err, &usage)) {
		_, _ = fmt.Fprintf(stderr, "Run '%s --help' for usage.\n", ran.CommandPath())
	}
	return exitError
}

// asPlugin makes the command lines that root suggests those of a kubectl plugin.
// The streams of root must be set.
func asPlugin(root *cobra.Command) {
	root.Annotations = map[string]string{cobra.CommandDisplayNameAnnotation: pluginName}
	// The scripts complete a command named cartographer, which the user of a
	// plugin does not type, so they are not offered.
	root.CompletionOptions.HiddenDefaultCmd = true
	// Their texts name the program too.
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	renameCommandLines(root)
}

func renameCommandLines(cmd *cobra.Command) {
	renamed := "${1}" + pluginName + " "
	cmd.Long = bareCommand.ReplaceAllString(cmd.Long, renamed)
	cmd.Example = bareCommand.ReplaceAllString(cmd.Example, renamed)
	for _, sub := range cmd.Commands() {
		renameCommandLines(sub)
	}
}

// rejectUnknownNames makes help and completion fail on a name that is not a
// command, where cobra prints help and succeeds. The streams of root must be set.
func rejectUnknownNames(root *cobra.Command, opts *globalOptions) {
	// cobra adds these two only as it runs, unless asked to before.
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	for _, cmd := range root.Commands() {
		switch cmd.Name() {
		case "help":
			checkHelpTopic(cmd)
		case "completion":
			checkShellName(cmd, opts)
		}
	}
}

func checkHelpTopic(help *cobra.Command) {
	show := help.Run
	help.RunE = func(cmd *cobra.Command, args []string) error {
		topic, rest, err := cmd.Root().Find(args)
		if err == nil {
			err = cobra.NoArgs(topic, rest)
		}
		if err != nil {
			return usageError{err}
		}
		show(cmd, args)
		return nil
	}
}

// checkShellName works through the help function, which the shells inherit:
// completion is not runnable, so cobra shows its help without a look at the
// arguments, and making it runnable would change that help.
func checkShellName(completion *cobra.Command, opts *globalOptions) {
	// cobra looks for the subcommand before it defines --help, and until then
	// takes the zsh of "completion -h zsh" for the value of -h.
	completion.InitDefaultHelpFlag()
	show := completion.HelpFunc()
	completion.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if err := cobra.NoArgs(cmd, cmd.Flags().Args()); err != nil {
			opts.unknownName = usageError{err}
			return
		}
		show(cmd, args)
	})
}

// errorText is the message of err with control characters escaped, as it can
// hold paths and other text from outside. Line breaks and the tabs that start a
// line stay, because some messages are laid out with them.
func errorText(err error) string {
	lines := strings.Split(err.Error(), "\n")
	for i, line := range lines {
		text := strings.TrimLeft(line, "\t")
		lines[i] = line[:len(line)-len(text)] + printable.Text(text)
	}
	return strings.Join(lines, "\n")
}

// borrowLogger makes slog's default logger, and klog, which client-go logs
// through, write to w, showing warnings and worse until level says otherwise,
// and returns a function that puts both back.
func borrowLogger(w io.Writer, level *slog.LevelVar) (restore func()) {
	// SetDefault also points the log package at the handler and clears its
	// flags, and setting the old default again undoes neither.
	logger, out, flags := slog.Default(), log.Writer(), log.Flags()
	klogState := klog.CaptureState()

	level.Set(slog.LevelWarn)
	handler := slog.NewTextHandler(printableLines{w}, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: withoutTime,
	})
	slog.SetDefault(slog.New(handler))
	klog.SetSlogLogger(slog.New(libraryLogs{handler}))

	return func() {
		klogState.Restore()
		slog.SetDefault(logger)
		log.SetOutput(out)
		log.SetFlags(flags)
	}
}

// libraryLogs gives what a library logs a lower standing than the same from
// cartographer, which reports what fails for itself: an error is a warning, so
// that --quiet hides it, and the rest is for --verbose.
type libraryLogs struct{ next slog.Handler }

// Enabled drops what is below info, klog's verbose levels: client-go writes
// request bodies and headers there.
func (h libraryLogs) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelInfo && h.next.Enabled(ctx, lowered(level))
}

func (h libraryLogs) Handle(ctx context.Context, r slog.Record) error {
	// logr hands over an error without asking Enabled.
	if !h.Enabled(ctx, r.Level) {
		return nil
	}
	r.Level = lowered(r.Level)
	return h.next.Handle(ctx, r)
}

func (h libraryLogs) WithAttrs(attrs []slog.Attr) slog.Handler {
	return libraryLogs{h.next.WithAttrs(attrs)}
}

func (h libraryLogs) WithGroup(name string) slog.Handler {
	return libraryLogs{h.next.WithGroup(name)}
}

func lowered(level slog.Level) slog.Level {
	if level >= slog.LevelError {
		return slog.LevelWarn
	}
	return slog.LevelDebug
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
	text := printable.Text(strings.TrimSuffix(string(line), "\n"))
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
		Short: "Visualize dependencies between Kubernetes objects",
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
