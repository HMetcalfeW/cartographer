package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	graphTree    = "tree"
	graphDOT     = "dot"
	graphMermaid = "mermaid"
	graphJSON    = "json"
	graphPNG     = "png"
	graphSVG     = "svg"
)

var (
	graphFormats = []string{graphTree, graphDOT, graphMermaid, graphJSON, graphPNG, graphSVG}
	// extensionFormats holds its extensions in lower case.
	extensionFormats = map[string]string{
		".txt":     graphTree,
		".dot":     graphDOT,
		".gv":      graphDOT,
		".mmd":     graphMermaid,
		".mermaid": graphMermaid,
		".json":    graphJSON,
		".png":     graphPNG,
		".svg":     graphSVG,
	}
)

// drawOptions are the flags that say what analyze draws, and where to.
type drawOptions struct {
	output outputOptions
	focus  string
	depth  int
	// pattern is --focus parsed, and nil without it.
	pattern *dependency.Pattern
}

func (o *drawOptions) addFlags(cmd *cobra.Command) {
	fs := cmd.Flags()
	o.output.addFlags(cmd,
		"Output `format`: tree, dot, mermaid, json, png or svg (default: from the extension of --out, else tree)",
		"Write to this `file`, or to stdout with -; png and svg need it (default: stdout)")
	fs.StringVar(&o.focus, "focus", "",
		"Show only what surrounds the objects that match this `pattern` ([[namespace/]Kind/]name globs)")
	fs.IntVar(&o.depth, "depth", 1, "How many links to follow from a --focus match, in each direction")
}

// validate rejects flags that do not go with each other, and settles the format
// and the pattern.
func (o *drawOptions) validate(cmd *cobra.Command) error {
	if err := o.resolveFormat(cmd); err != nil {
		return err
	}
	return o.parseFocus(cmd.Flags().Changed("focus"), cmd.Flags().Changed("depth"))
}

// resolveFormat is outputOptions.resolve and the stricter rules of analyze.
func (o *drawOptions) resolveFormat(cmd *cobra.Command) error {
	if err := o.output.resolve(cmd); err != nil {
		return err
	}
	given, implied := cmd.Flags().Changed("output"), o.output.implied()
	format, out := o.output.format, o.output.out
	switch {
	case given && implied != "" && implied != format:
		return usagef("--output %s does not fit --out %q, which names %s", format, out, implied)
	case !given && implied == "" && out != "" && out != stdinPath:
		return usagef("--out %q: unknown extension; choose the format with -o", out)
	case out == "" && (format == graphPNG || format == graphSVG):
		return usagef("-o %s needs --out FILE, or --out - for stdout", format)
	}
	return nil
}

func (o *drawOptions) parseFocus(focused, deepened bool) error {
	switch {
	case o.depth < 0:
		return usagef("--depth cannot be negative")
	case deepened && !focused:
		return usagef("--depth can only be used with --focus")
	case !focused:
		return nil
	}
	pattern, err := dependency.ParsePattern(o.focus)
	if err != nil {
		return usagef("--focus: %w", err)
	}
	o.pattern = &pattern
	return nil
}

func newAnalyzeCmd(global *globalOptions) *cobra.Command {
	opts := &inputOptions{}
	draw := &drawOptions{output: outputOptions{
		formats: graphFormats, extensions: extensionFormats,
		reportKeys: []string{"schemaVersion", "nodes", "edges"},
	}}
	cmd := &cobra.Command{
		Use:   "analyze [PATH... | -]",
		Short: "Analyze Kubernetes manifests and generate a dependency graph",
		Long: `Show how the objects in Kubernetes manifests depend on each other.

PATH is a manifest file or a directory of them. Without it, or with "-", the
manifests are read from stdin. Several paths, of which one may be "-", are read
as one input. A file among several that holds no Kubernetes object gives a
warning instead of an error. With --cluster, analyze reads a live cluster
instead, and takes no PATH.

By default, analyze prints a tree on stdout. A link goes from an object to one
that it depends on. The tree shows a link as one row, with all its reasons.
Pods and ReplicaSets that belong to another object are left out unless
--exclude or the config says otherwise.

Use -o for another format and --out to write a file. Without -o, the extension
of the file picks the format: .txt (tree), .dot, .gv, .mmd, .mermaid, .json,
.png or .svg. The png and svg formats need Graphviz, and --out.

Use --focus to see only some objects, what they need and what needs them, up
to --depth links away. A pattern is a name, Kind/name or namespace/Kind/name.
Each part may be a glob.

The exit code is 0 when the result is written, and 2 on an error, such as a
--focus pattern that matches nothing.`,
		Example: `  cartographer analyze manifests.yaml
  cartographer analyze ./manifests --out graph.svg
  cartographer analyze manifests.yaml --focus Deployment/api --depth 2
  helm template ./chart | cartographer analyze - -o mermaid
  cartographer analyze --cluster --namespace prod --focus 'Service/*'`,
		Args: pathArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAnalyze(cmd, global, opts, draw, args)
		},
	}

	opts.addFlags(cmd)
	draw.addFlags(cmd)
	return cmd
}

func runAnalyze(cmd *cobra.Command, global *globalOptions, opts *inputOptions, draw *drawOptions, paths []string) error {
	if err := opts.validate(paths...); err != nil {
		return err
	}
	if err := draw.validate(cmd); err != nil {
		return err
	}

	in, err := opts.readAll(cmd, global, paths)
	if err != nil {
		return err
	}
	if err := draw.output.checkNotRead(cmd.InOrStdin(), in); err != nil {
		return err
	}

	g := in.graph()
	if draw.pattern != nil {
		roots, err := mustMatch(in, g, *draw.pattern, "--focus ")
		if err != nil {
			return err
		}
		g = g.Neighborhood(roots, draw.depth)
	}
	if len(g.Connected()) == 0 {
		printNotices(cmd, global, []string{noLinks(len(g.Nodes))})
	}

	data, err := render(cmd.Context(), g, draw.output.format, in.title)
	if err != nil {
		return err
	}
	return writeOutput(cmd.OutOrStdout(), draw.output.out, data)
}

func noLinks(resources int) string {
	noun := "resources"
	if resources == 1 {
		noun = "resource"
	}
	return fmt.Sprintf("no links found among %d %s", resources, noun)
}

// render draws g in one of graphFormats.
func render(ctx context.Context, g *dependency.Graph, format, title string) ([]byte, error) {
	switch format {
	case graphTree:
		return []byte(dependency.GenerateTree(g, dependency.TreeOptions{Title: title})), nil
	case graphDOT:
		return []byte(dependency.GenerateDOT(g)), nil
	case graphMermaid:
		return []byte(dependency.GenerateMermaid(g)), nil
	case graphJSON:
		return []byte(dependency.GenerateJSON(g)), nil
	}
	data, err := dependency.RenderImage(ctx, g, format)
	if err != nil {
		return nil, fmt.Errorf("failed to render %s: %w", format, err)
	}
	return data, nil
}
