package cmd

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HMetcalfeW/cartographer/internal/printable"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	noInputForWhy = "no input: give --file, pipe manifests on stdin, or use --cluster"
)

type whyOptions struct {
	input inputOptions
	files []string
}

func newWhyCmd(global *globalOptions) *cobra.Command {
	opts := &whyOptions{}
	cmd := &cobra.Command{
		Use:   "why TARGET [SOURCE]",
		Short: "Show what depends on an object, and through what",
		Long: `Show what depends on an object, and through what.

TARGET and SOURCE name objects: a name, Kind/name or namespace/Kind/name. Each
part may be a glob. An object that the input refers to but lacks can be named
too.

"why TARGET" prints a tree under each object that matches TARGET: what depends
on it, what depends on that, and so on. "why TARGET SOURCE" prints the shortest
chain of links that leads from SOURCE to TARGET. In this form each argument
must mean one object: the one that it names in full, or else the only one it
matches. A link goes from an object to one that it depends on, and is shown as
one row, with all its reasons.

Excluded objects, by default Pods and ReplicaSets that belong to another
object, are not shown.

The manifests are read from stdin, from the files and directories that --file
names, or from a cluster with --cluster.

The exit code is 0 on an answer, 1 when no path leads from SOURCE to TARGET,
and 2 on an error, such as a pattern that matches nothing.`,
		Example: `  helm template ./chart | cartographer why Secret/db-creds
  cartographer why Secret/db-creds Ingress/shop --file ./manifests
  cartographer why 'ConfigMap/*' --cluster --namespace shop`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWhy(cmd, global, opts, args)
		},
	}

	opts.input.addFlags(cmd)
	cmd.Flags().StringArrayVarP(&opts.files, "file", "f", nil,
		"Manifest `file` or directory to read, or - for stdin; repeatable (default: stdin)")
	return cmd
}

func runWhy(cmd *cobra.Command, global *globalOptions, opts *whyOptions, args []string) error {
	patterns, err := opts.validate(cmd, args)
	if err != nil {
		return err
	}
	in, err := opts.input.readAll(cmd, global, opts.files)
	if err != nil {
		return err
	}

	g := in.graph()
	if len(patterns) == 1 {
		return writeDependents(cmd.OutOrStdout(), in, g, patterns[0])
	}
	return writePath(cmd, in, g, patterns[0], patterns[1])
}

// validate rejects wrong flags and returns the arguments as patterns.
func (o *whyOptions) validate(cmd *cobra.Command, args []string) ([]dependency.Pattern, error) {
	named := cmd.Flags().Changed("file")
	switch {
	case o.input.cluster && named:
		return nil, usagef("--cluster and --file are mutually exclusive")
	case slices.Contains(o.files, ""):
		return nil, usagef("--file is empty")
	}
	if err := o.input.validate(o.files...); err != nil {
		return nil, err
	}
	// Ahead of load, whose message is about a PATH.
	if !o.input.cluster && !named && isTerminal(cmd.InOrStdin()) {
		return nil, usagef(noInputForWhy)
	}
	patterns, err := parsePatterns(args)
	if err != nil {
		return nil, usagef("%w", err)
	}
	return patterns, nil
}

// writeDependents draws what depends on each object that target matches.
func writeDependents(w io.Writer, in *input, g *dependency.Graph, target dependency.Pattern) error {
	targets, err := mustMatch(in, g, target, "")
	if err != nil {
		return err
	}
	var sb strings.Builder
	shown, all := dependedOn(g), dependedOn(in.fullGraph())
	drawn := slices.ContainsFunc(targets, func(r dependency.Ref) bool { return shown[r] })
	if drawn {
		sb.WriteString(dependency.GenerateTree(g, dependency.TreeOptions{Roots: targets, Invert: true, Bare: true}))
	}
	for _, r := range targets {
		switch id := printable.Text(r.ID()); {
		case shown[r]:
		case all[r]:
			fmt.Fprintf(&sb, "only excluded resources depend on %s; --exclude '' shows them\n", id)
		case !drawn:
			fmt.Fprintf(&sb, "nothing in the input depends on %s\n", id)
		}
	}
	return writeOutput(w, "", []byte(sb.String()))
}

// dependedOn returns the nodes of g that something depends on.
func dependedOn(g *dependency.Graph) map[dependency.Ref]bool {
	refs := make(map[dependency.Ref]bool)
	for _, e := range g.Edges {
		refs[e.To] = true
	}
	return refs
}

// writePath draws the shortest chain from source to target, and returns
// errFound when there is none.
func writePath(cmd *cobra.Command, in *input, g *dependency.Graph, target, source dependency.Pattern) error {
	to, err := onlyMatch(in, g, target)
	if err != nil {
		return err
	}
	from, err := onlyMatch(in, g, source)
	if err != nil {
		return err
	}
	if from == to {
		return writeOutput(cmd.OutOrStdout(), "", fmt.Appendf(nil,
			"TARGET and SOURCE are the same resource, %s\n", printable.Text(to.ID())))
	}

	path := g.Path(from, to)
	if path == nil {
		hidden := ""
		if in.fullGraph().Path(from, to) != nil {
			hidden = " except through excluded resources; --exclude '' shows it"
		}
		// The answer, not a warning, so --quiet keeps it.
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "no path from %s to %s%s\n",
			printable.Text(from.ID()), printable.Text(to.ID()), hidden)
		return errFound
	}
	// All the nodes, so that names show a namespace as they do for the input.
	chain := &dependency.Graph{Nodes: g.Nodes, Edges: path}
	tree := dependency.GenerateTree(chain, dependency.TreeOptions{Roots: []dependency.Ref{from}, Bare: true})
	return writeOutput(cmd.OutOrStdout(), "", []byte(tree))
}

// onlyMatch is the one object that p means. An entry that is the ID or the
// tree's name of an object means that object even when it is a glob that matches
// others, as the ID of a generateName object holds a "*".
func onlyMatch(in *input, g *dependency.Graph, p dependency.Pattern) (dependency.Ref, error) {
	names := g.DisplayNames()
	for _, n := range g.Nodes {
		if p.String() == n.ID() || p.String() == names[n.Ref] {
			return n.Ref, nil
		}
	}

	refs, err := mustMatch(in, g, p, "")
	if err != nil {
		return dependency.Ref{}, err
	}
	if len(refs) == 1 {
		return refs[0], nil
	}
	var list strings.Builder
	for _, r := range refs {
		list.WriteString("\n\t" + printable.Text(r.ID()))
	}
	return dependency.Ref{}, fmt.Errorf("%s matches %d resources; give one of:%s",
		printable.Text(p.String()), len(refs), list.String())
}
