package cmd

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	noInputForWhy = "no input: give --file, pipe manifests on stdin, or use --cluster"
)

type whyOptions struct {
	input inputOptions
	file  string
}

func newWhyCmd(global *globalOptions) *cobra.Command {
	opts := &whyOptions{}
	cmd := &cobra.Command{
		Use:   "why TARGET [SOURCE]",
		Short: "Show what depends on a resource, and through what",
		Long: `Show what depends on a resource, and through what.

TARGET and SOURCE name resources: a name, Kind/name or namespace/Kind/name.
Each part may be a glob.

"why TARGET" draws a tree under each resource that matches TARGET: what depends
on it, what depends on that, and so on. "why TARGET SOURCE" shows the shortest
chain of links that leads from SOURCE to TARGET. There each argument must mean
one resource: the one that it names in full, or else the only one it matches.

The manifests are read from stdin, from the file or directory that --file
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
	cmd.Flags().StringVarP(&opts.file, "file", "f", "",
		"Manifest file or directory to read, or - for stdin (default: stdin)")
	return cmd
}

func runWhy(cmd *cobra.Command, global *globalOptions, opts *whyOptions, args []string) error {
	patterns, err := opts.validate(cmd, args)
	if err != nil {
		return err
	}
	inputs, err := opts.input.read(cmd, global, opts.file)
	if err != nil {
		return err
	}

	in := inputs[0]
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
	case named && o.file == "":
		return nil, usagef("--file is empty")
	}
	if err := o.input.validate(o.file); err != nil {
		return nil, err
	}
	// Ahead of load, whose message is about a PATH.
	if !o.input.cluster && o.file == "" && isTerminal(cmd.InOrStdin()) {
		return nil, usagef(noInputForWhy)
	}
	patterns, err := parsePatterns(args)
	if err != nil {
		return nil, usagef("%w", err)
	}
	return patterns, nil
}

// writeDependents draws what depends on each node that target matches.
func writeDependents(w io.Writer, in *input, g *dependency.Graph, target dependency.Pattern) error {
	targets, err := mustMatch(in, g, target, "")
	if err != nil {
		return err
	}
	if dependedOn(g, targets) {
		tree := dependency.GenerateTree(g, dependency.TreeOptions{Roots: targets, Invert: true, Bare: true})
		return writeOutput(w, "", []byte(tree))
	}

	var sb strings.Builder
	for _, r := range targets {
		fmt.Fprintf(&sb, "nothing in the input depends on %s\n", dependency.PrintableText(r.ID()))
	}
	return writeOutput(w, "", []byte(sb.String()))
}

// dependedOn reports whether anything depends on one of refs.
func dependedOn(g *dependency.Graph, refs []dependency.Ref) bool {
	wanted := make(map[dependency.Ref]bool, len(refs))
	for _, r := range refs {
		wanted[r] = true
	}
	return slices.ContainsFunc(g.Edges, func(e dependency.Edge) bool { return wanted[e.To] })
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
			"TARGET and SOURCE are the same resource, %s\n", dependency.PrintableText(to.ID())))
	}

	path := g.Path(from, to)
	if path == nil {
		// The answer, not a warning, so --quiet keeps it.
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "no path from %s to %s\n",
			dependency.PrintableText(from.ID()), dependency.PrintableText(to.ID()))
		return errFound
	}
	// All the nodes, so that names show a namespace as they do for the input.
	chain := &dependency.Graph{Nodes: g.Nodes, Edges: path}
	tree := dependency.GenerateTree(chain, dependency.TreeOptions{Roots: []dependency.Ref{from}, Bare: true})
	return writeOutput(cmd.OutOrStdout(), "", []byte(tree))
}

// onlyMatch is the one node that p means. An entry that is the ID or the tree's
// name of a node means that node even when it is a glob that matches others, as
// the ID of a generateName object holds a "*".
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
		list.WriteString("\n\t" + dependency.PrintableText(r.ID()))
	}
	return dependency.Ref{}, fmt.Errorf("%s matches %d resources; give one of:%s",
		dependency.PrintableText(p.String()), len(refs), list.String())
}

// mustMatch is matching in g, a graph of in, with an error when nothing does.
// option is the flag that gave the pattern, with a space after it, or empty for
// an argument.
func mustMatch(in *input, g *dependency.Graph, p dependency.Pattern, option string) ([]dependency.Ref, error) {
	if refs := matching(g, p); len(refs) > 0 {
		return refs, nil
	}

	entry := p.String()
	err := fmt.Errorf("%s%s: no resource matches", option, entry)
	// Someone who copies the name of a Pod from kubectl must learn that it is
	// there, and hidden.
	if len(matching(in.fullGraph(), p)) > 0 {
		return nil, fmt.Errorf("%w; what it matches is excluded by --exclude, the config or the default "+
			"(--exclude '' excludes nothing)", err)
	}
	// "Kind" alone is read as a name, and "namespace/Kind" as a kind and a name,
	// so show how to write the kind. ParsePattern rejects a fourth part.
	if kind, parseErr := dependency.ParsePattern(entry + "/*"); parseErr == nil && len(matching(g, kind)) > 0 {
		err = fmt.Errorf("%w; for the kind, write %s'%s/*'", err, option, entry)
	}
	return nil, err
}
