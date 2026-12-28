package cmd

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/internal/printable"
	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/cluster"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	formatText   = "text"
	formatJSON   = "json"
	formatGitHub = "github"
)

var (
	reportFormats = []string{formatText, formatJSON, formatGitHub}
	// reportExtensions holds its extensions in lower case.
	reportExtensions = map[string]string{".txt": formatText, ".json": formatJSON}
)

type checkOptions struct {
	input             inputOptions
	output            outputOptions
	assumeExists      []string
	baseline          string
	images, selectors bool
}

func newCheckCmd(global *globalOptions) *cobra.Command {
	opts := &checkOptions{output: outputOptions{
		formats: reportFormats, extensions: reportExtensions,
		reportKeys: []string{"schemaVersion", "findings", "skipped"},
	}}
	cmd := &cobra.Command{
		Use:   "check [PATH... | -]",
		Short: "Find references to objects, keys and ports that the input lacks",
		Long: `Find references to objects, keys and ports that the input lacks.

PATH is a manifest file or a directory of them. Without it, or with "-", the
manifests are read from stdin. Several paths, of which one may be "-", are read
as one input. A file among several that holds no Kubernetes object gives a
warning instead of an error. With --cluster, check reads a live cluster
instead, and takes no PATH.

check prints each finding, and then a line that counts the findings and the
skipped references. -o json lists each skipped reference too. The text output
is empty when there is no finding, no skipped reference and no baseline entry
that no longer applies.

A key is reported when a pod reads it from a ConfigMap or Secret that is in the
input and has no such key.

A port is reported when an Ingress, a Gateway API route, a webhook, an
APIService or a CRD conversion webhook names one that its Service does not
have. It is also reported when a Service has a named targetPort that no pod it
selects has under the protocol of that Service port. An init container counts
for this only as a sidecar, with restartPolicy Always.

A port is also reported when a probe or lifecycle hook names one that its own
container does not have, and when a ServiceMonitor or PodMonitor names one that
nothing it selects has. A route's sectionName is reported when its Gateway or
ListenerSet is in the input, lists listeners and has none of that name.

Some ports are not checked: a targetPort or backend port of an ExternalName
Service, and a targetPort of a headless Service. A port that a selector looks
for is not reported on a Pod, Job or CronJob that lists no ports. The operator
of a custom workload may add ports, so nothing is reported for a probe of a
container there that lists none, or for a selector that finds such a workload
without any port. A probe or lifecycle hook is not checked in a container that
no file gives an image, as in a patch without its base.

A "${...}" in a name is filled in later. When the missing object, key, port or
listener has one, check skips the reference, as placeholder if no other reason
comes first. A declared key, port or listener name with a "${...}" may stand
for the name that is asked for, but only where the text around each "${...}"
fits. Then nothing is said of it. With --cluster, every name is read as it is
written.

In files, a "${...}" in a port number field is a number. The port names of a
Service that has one are still checked. A port that is asked for by number on
that Service, and that it does not list, is skipped as placeholder. A
targetPort or monitor port is skipped as placeholder too when a "${...}" in a
selector or a label may change what is selected, so that the port may not be
missing.

check skips other references too, such as optional ones, those that point
outside the input, and a key of a ConfigMap or Secret that has no keys at all.
To skip what one object needs from another, annotate the object that needs it:
  cartographer/ignore-missing: "Secret/db-password: added by the deploy job"

With --images, it also reports the images of containers and init containers
that have no digest and either no tag or the tag "latest", because what they
name can change. An image without a tag is skipped as placeholder when the part
after its last "/" has a "${...}". --exclude and --baseline apply to these
findings. The annotation does not.

A controller makes objects from its pod template, as a CronJob makes Jobs. A
finding about such an object that only repeats one about its controller is left
out, unless --exclude leaves out the controller. This holds for findings about
objects, keys, ports and images.

With --selectors, it also reports a Service, PodDisruptionBudget or
NetworkPolicy whose selector matches no pods in the input. It is off by default
because operators often start the pods later. A selector is skipped as external
when the input has no pods or pod templates in the namespace of its object,
unless --cluster -A read the whole cluster. --exclude and --baseline apply to
these too, and the annotation does not. A selector with a label that Kubernetes
sets on running pods, such as statefulset.kubernetes.io/pod-name, is not
checked. A selector that selects nothing only until a "${...}" in it, or in a
pod label, is filled in is skipped as placeholder.

Each finding names the file and line where the object that it is about begins,
and the Helm template if the manifest names one. An object that --cluster read
has no file. With -o github, each finding is a GitHub workflow command, which
marks that line of a pull request. A finding about stdin marks no line. Paths
are written as given, so run check from the root of the repository.

The exit code is 0 without findings, 1 with findings, which include WARN lines,
and 2 on an error.`,
		Example: `  cartographer check ./manifests
  helm template ./chart | cartographer check -
  cartographer check k8s/*.yaml

  # Also report images such as "nginx" or "nginx:latest".
  cartographer check ./manifests --images

  # Also report a selector with a typo in a label.
  cartographer check ./manifests --selectors

  # In a GitHub workflow, mark each finding on its line.
  cartographer check ./manifests -o github

  # Accept what is missing today, then fail only on what is new.
  cartographer check ./manifests -o json --out baseline.json
  cartographer check ./manifests --baseline baseline.json`,
		Args: pathArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCheck(cmd, global, opts, args)
		},
	}

	opts.input.addFlags(cmd)
	flags := cmd.Flags()
	// Not a StringSlice, which drops what follows a line break.
	flags.StringArrayVar(&opts.assumeExists, "assume-exists", nil,
		"[namespace/]Kind/name globs of objects to treat as present, such as 'Secret/*'; repeatable")
	flags.BoolVar(&opts.images, "images", false, "Also report images that have no digest and either no tag or the tag latest")
	flags.BoolVar(&opts.selectors, "selectors", false, "Also report selectors that match no pods")
	flags.StringVar(&opts.baseline, "baseline", "", "Earlier JSON report whose findings are not reported again")
	opts.output.addFlags(cmd,
		"Report `format`: text, json or github (default: from the extension of --out, else text)",
		"File to write the report to instead of stdout")
	return cmd
}

// runCheck writes the report, and returns errFound when it has findings.
func runCheck(cmd *cobra.Command, global *globalOptions, opts *checkOptions, paths []string) error {
	assume, err := opts.validate(cmd, paths)
	if err != nil {
		return err
	}
	// Before the input, so that a bad file does not wait for a cluster. An empty
	// name, as from an unset variable, is an error rather than no baseline.
	var (
		baseline     []check.Finding
		overBaseline bool
	)
	if cmd.Flags().Changed("baseline") {
		if baseline, err = readBaseline(opts.baseline); err != nil {
			return err
		}
		overBaseline = opts.output.writes(opts.baseline)
		// Before the input, whose warnings could go into the baseline.
		if overBaseline && writesThrough(opts.output.out) {
			return opts.refuseAppend(cmd)
		}
		// Any other format leaves a file that no later run can read.
		if overBaseline && opts.output.format != formatJSON {
			return usagef("--out %q is the baseline, which only a JSON report may replace: use -o json", opts.output.out)
		}
	}
	in, err := opts.input.readAll(cmd, global, paths)
	if err != nil {
		return err
	}
	if err := opts.output.checkNotRead(cmd.InOrStdin(), in); err != nil {
		return err
	}

	g := in.fullGraph()
	report := check.Run(g, check.Options{
		Excluded:       func(r dependency.Ref) bool { return in.excluded(g, r) },
		Read:           readKinds(in.listed, in.unlisted),
		Complete:       opts.input.allNamespaces,
		AssumeExists:   assume,
		Baseline:       baseline,
		Images:         opts.images,
		Selectors:      opts.selectors,
		NamespaceGiven: in.namespaceGiven,
		Sources:        in.sources,
	})
	printNotices(cmd, global, report.Warnings)
	if overBaseline {
		if lost := report.Lost(baseline); lost > 0 {
			return usagef("--out %q is the baseline, and this run would drop %d of its %d entries: "+
				"it did not find them or did not check them. To drop them, run again without --baseline. "+
				"To keep them, write to another file", opts.output.out, lost, len(baseline))
		}
	}

	var data string
	switch opts.output.format {
	case formatJSON:
		data = report.JSON()
	case formatGitHub:
		data = report.GitHub()
	default:
		data = report.Text()
	}
	if err := writeOutput(cmd.OutOrStdout(), opts.output.out, []byte(data)); err != nil {
		return err
	}
	if len(report.Findings) > 0 {
		return errFound
	}
	return nil
}

// refuseAppend rejects an --out that is the baseline and is written through an
// open descriptor, which would leave two reports in one file.
func (o *checkOptions) refuseAppend(cmd *cobra.Command) error {
	// The message must not go into the baseline either.
	if isFileOf(os.Stderr, o.baseline) {
		other := io.Discard
		if !isFileOf(os.Stdout, o.baseline) {
			other = cmd.OutOrStdout()
		}
		cmd.Root().SetErr(other)
	}
	return usagef("--out %q is the baseline, and writing to it through an open descriptor, such as stdout "+
		"or stderr, would not replace it: give the file's own name and redirect no output to it", o.output.out)
}

// validate rejects wrong flags and returns the patterns of --assume-exists.
func (o *checkOptions) validate(cmd *cobra.Command, paths []string) ([]dependency.Pattern, error) {
	if err := o.input.validate(paths...); err != nil {
		return nil, err
	}
	entries := splitList(o.assumeExists)
	for _, entry := range entries {
		// Alone it would be a name, while --exclude reads it as a kind.
		if !strings.Contains(entry, "/") {
			return nil, usagef("--assume-exists: %q has no \"/\": write Kind/name, for example Secret/*", entry)
		}
	}
	patterns, err := parsePatterns(entries)
	if err != nil {
		return nil, usagef("--assume-exists: %w", err)
	}
	if err := o.output.resolve(cmd); err != nil {
		return nil, err
	}
	if o.baseline == stdinPath {
		return nil, usagef("--baseline takes a file, not stdin")
	}
	return patterns, nil
}

func readBaseline(path string) ([]check.Finding, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open baseline: %w", printable.PathError(err))
	}
	defer func() { _ = file.Close() }()

	known, err := check.ReadBaseline(file)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", path, err)
	}
	return known, nil
}

// readKinds returns check.Options.Read, which says whether the run read a kind.
// The run listed the kinds in listed. The cluster also has those in unlisted,
// which were not listed. It is nil for files, where every kind was read.
func readKinds(listed, unlisted []schema.GroupKind) func(schema.GroupKind) bool {
	if listed == nil {
		return nil
	}
	return func(target schema.GroupKind) bool {
		// A reference may give no API group, or an old one, for a built-in kind.
		builtIn := dependency.BuiltInGroup(target.Group)
		// Without a group it may also name a custom kind, unless a built-in kind
		// has that name.
		anyGroup := target.Group == "" && !cluster.ListsBuiltIn(target.Kind)
		// The object may then be in any group that serves the kind.
		if anyGroup && slices.ContainsFunc(unlisted, func(gk schema.GroupKind) bool { return gk.Kind == target.Kind }) {
			return false
		}
		return slices.ContainsFunc(listed, func(gk schema.GroupKind) bool {
			return gk.Kind == target.Kind &&
				(anyGroup || gk.Group == target.Group || builtIn && dependency.BuiltInGroup(gk.Group))
		})
	}
}
