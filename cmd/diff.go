package cmd

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	formatMarkdown = "markdown"
)

var (
	diffFormats = []string{formatText, formatJSON, formatMarkdown}
	// diffExtensions holds its extensions in lower case.
	diffExtensions = map[string]string{
		".txt":      formatText,
		".json":     formatJSON,
		".md":       formatMarkdown,
		".markdown": formatMarkdown,
	}
)

type diffOptions struct {
	input  inputOptions
	output outputOptions
}

func newDiffCmd(global *globalOptions) *cobra.Command {
	opts := &diffOptions{output: outputOptions{
		formats: diffFormats, extensions: diffExtensions,
		reportKeys: []string{"schemaVersion", "resources", "links", "broken", "fixed"},
	}}
	cmd := &cobra.Command{
		Use:   "diff OLD NEW",
		Short: "Show which objects and links a change adds, removes or changes",
		Long: `Show what a change does to manifests: which objects and links it adds and
removes, which objects it changes, and which references it breaks and fixes.

OLD and NEW are each a manifest file or a directory of them. One of the two may
be "-" for stdin. diff prints the changes, and its text output is empty when
there are none.

The output calls an object a "resource". Here a link is one reason that an
object depends on another, so two reasons between the same two objects are two
links.

Objects are matched by namespace, kind and name. An object has changed when
anything outside its metadata and status differs, or its annotations do.
Its own labels do not count. Each changed object is listed with the objects of
NEW that need it, but not with the fields that changed.

ConfigMaps and Secrets whose names differ only in a Kustomize hash are matched
too, and listed as one changed object with its old name. They are not matched
when NEW still refers to the old name, or when it is not clear which name
replaced which.

diff runs the default rules of check on OLD and on NEW, without --images,
--selectors or a baseline. A CustomResourceDefinition in either OLD or NEW
counts for both. The cartographer/ignore-missing annotation applies as it does
in check.

A reference is listed as broken when check reports it for NEW, and for OLD
neither reports it nor skips it as external. A reference is listed as fixed
when check reports it for OLD, and for NEW neither reports nor skips it.

check skips a reference as external when NEW declares no object in the
namespace that it points to, or none of its cluster-scoped kind. diff still
lists it as broken when the change removed the object that it needs, or stopped
that object from being made.

check leaves out a finding that only repeats one about a controller. diff does
not list it either, but counts it as reported. So a reference that was left out
of OLD this way is not broken in NEW, and one that is left out of NEW is not
fixed.

When the missing object, key, port or listener has a "${...}", which is filled
in later, check skips the reference. diff reads the name as it is written. It
lists the reference as broken only when OLD writes or makes that exact name,
and never lists it as fixed.

A targetPort or probe port that is a "${...}" is a number when OLD or NEW also
writes that "${...}" in a port number field. diff does not list it as broken.
check also skips a targetPort or monitor port when a "${...}" in a selector or
a label may change what is selected. diff lists such a port as broken when OLD
did not lack it, and never lists it as fixed.

A missing key, port or listener is not fixed while NEW lacks the whole object.
When check reports for OLD that an object is missing, and NEW has the object
without the key, port or listener that is needed, the reference is neither
broken nor fixed.

A port that a Service or monitor selects is the same reference whichever object
is named for it. It is not fixed when the Service or monitor stays and no longer
selects that object.

Compare rendered manifests on both sides: objects read from a cluster have
fields that the server added, so they show as changed.

The exit code is 0 when nothing changed, 1 when something did, and 2 on an
error. --out writes its file whether or not something changed.`,
		Example: `  cartographer diff ./main ./branch
  helm get manifest shop > old.yaml
  helm template shop ./chart -f values.yaml --no-hooks | cartographer diff old.yaml -
  cartographer diff old.yaml new.yaml -o markdown --out comment.md`,
		Args: diffArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDiff(cmd, global, opts, args[0], args[1])
		},
	}

	opts.input.addObjectFlags(cmd, "Namespace of objects that name none")
	opts.output.addFlags(cmd,
		"Output `format`: text, json or markdown (default: from the extension of --out, else text)",
		"File to write the changes to instead of stdout")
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
	if err := opts.output.checkNotRead(cmd.InOrStdin(), inputs...); err != nil {
		return err
	}

	// Both sides get the scope that either declares. Else a CRD that one side adds
	// would change the ID of every object of its kind.
	inputs[0].scopeFrom, inputs[1].scopeFrom = inputs[1].objs, inputs[0].objs
	d := dependency.Compare(inputs[0].graph(), inputs[1].graph())
	old, report := checkInput(inputs[0], false), checkInput(inputs[1], false)
	// Only the warnings of NEW: nobody can act on those of OLD.
	printNotices(cmd, global, report.Warnings)
	d.Broken, d.Fixed = check.Changes(old, report, checkInput(inputs[1], true), d)
	if err := writeOutput(cmd.OutOrStdout(), opts.output.out, renderDiff(d, opts.output.format)); err != nil {
		return err
	}
	if !d.Empty() {
		return errFound
	}
	return nil
}

// checkInput runs the default rules of check on in. With complete, no target
// counts as outside the input.
func checkInput(in *input, complete bool) check.Report {
	g := in.fullGraph()
	return check.Run(g, check.Options{
		Excluded:       func(r dependency.Ref) bool { return in.excluded(g, r) },
		ScopeFrom:      in.scopeFrom,
		Complete:       complete,
		NamespaceGiven: in.namespaceGiven,
		AsWritten:      true,
		Sources:        in.sources,
	})
}

func (o *diffOptions) validate(cmd *cobra.Command) error {
	if err := o.input.validate(""); err != nil {
		return err
	}
	return o.output.resolve(cmd)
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
