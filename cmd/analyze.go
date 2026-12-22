package cmd

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	log "github.com/sirupsen/logrus"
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
	format, out, focus string
	depth              int
	// pattern is --focus parsed, and nil without it.
	pattern *dependency.Pattern
}

func (o *drawOptions) addFlags(cmd *cobra.Command) {
	fs := cmd.Flags()
	fs.StringVarP(&o.format, "output", "o", "",
		"Output `format`: tree, dot, mermaid, json, png or svg (default: from the extension of --out, else tree)")
	fs.StringVar(&o.out, "out", "", "Write to this `file`, or to stdout with -; png and svg need it (default: stdout)")
	fs.StringVar(&o.focus, "focus", "",
		"Show only what surrounds the resources that match this `pattern` ([[namespace/]Kind/]name globs)")
	fs.IntVar(&o.depth, "depth", 1, "How many links to follow from a --focus match, in each direction")
}

// validate rejects flags that do not go with each other, and settles the format
// and the pattern.
func (o *drawOptions) validate(cmd *cobra.Command) error {
	if err := o.resolveFormat(cmd.Flags().Changed("output")); err != nil {
		return err
	}
	return o.parseFocus(cmd.Flags().Changed("focus"), cmd.Flags().Changed("depth"))
}

func (o *drawOptions) resolveFormat(given bool) error {
	implied := extensionFormats[strings.ToLower(filepath.Ext(o.out))]
	switch {
	case given && !slices.Contains(graphFormats, o.format):
		return unknownFormat(o.format, graphFormats)
	case given && implied != "" && implied != o.format:
		return usagef("--output %s does not fit --out %q, which names %s", o.format, o.out, implied)
	case !given && implied != "":
		o.format = implied
	case !given && o.out != "" && o.out != stdinPath:
		return usagef("--out %q: unknown extension; choose the format with -o", o.out)
	case !given:
		o.format = graphTree
	}
	if o.out == "" && (o.format == graphPNG || o.format == graphSVG) {
		return usagef("-o %s needs --out FILE, or --out - for stdout", o.format)
	}
	return nil
}

func unknownFormat(format string, known []string) error {
	last := len(known) - 1
	return usagef("unknown output format %q: use %s or %s", format, strings.Join(known[:last], ", "), known[last])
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
	draw := &drawOptions{}
	cmd := &cobra.Command{
		Use:   "analyze [PATH | -]",
		Short: "Analyze Kubernetes manifests and generate a dependency graph",
		Long: `Show how the resources in Kubernetes manifests depend on each other.

PATH is a manifest file or a directory of them. Without it, or with "-", the
manifests are read from stdin.

The result is a tree on stdout. Use -o for another format and --out to write a
file. Without -o, the extension of the file picks the format: .txt (tree),
.dot, .gv, .mmd, .mermaid, .json, .png or .svg. The png and svg formats need
Graphviz.

Use --focus to see only some resources, what they need and what needs them,
up to --depth links away. A pattern is a name, Kind/name or
namespace/Kind/name. Each part may be a glob.`,
		Example: `  cartographer analyze manifests.yaml
  cartographer analyze ./manifests --out graph.svg
  cartographer analyze manifests.yaml --focus Deployment/api --depth 2
  helm template ./chart | cartographer analyze - -o mermaid
  cartographer analyze --cluster --namespace prod --focus 'Service/*'`,
		Args: pathArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := ""
			if len(args) > 0 {
				path = args[0]
			}
			return runAnalyze(cmd, global, opts, draw, path)
		},
	}

	opts.addFlags(cmd)
	draw.addFlags(cmd)
	return cmd
}

func runAnalyze(cmd *cobra.Command, global *globalOptions, opts *inputOptions, draw *drawOptions, path string) error {
	if err := opts.validate(path); err != nil {
		return err
	}
	if err := draw.validate(cmd); err != nil {
		return err
	}

	cfg, err := loadConfig(global.config)
	if err != nil {
		return err
	}
	in, err := opts.load(cmd.Context(), cfg, cmd.InOrStdin(), path)
	if in != nil && !global.quiet {
		printNotices(cmd.ErrOrStderr(), in.notices)
	}
	if err != nil {
		return err
	}

	logger := log.WithFields(log.Fields{"func": "analyze", "input": in.title})
	logger.WithField("count", len(in.objs)).Info("Loaded resources")
	g := in.graph()
	if draw.pattern != nil {
		if g, err = around(g, *draw.pattern, draw.depth); err != nil {
			return err
		}
	}
	logger.WithField("nodes", len(g.Connected())).Info("Built dependency graph")
	if len(g.Connected()) == 0 && !global.quiet {
		printNotices(cmd.ErrOrStderr(), []string{noLinks(len(g.Nodes))})
	}

	data, err := render(cmd.Context(), g, draw.format, in.title)
	if err != nil {
		return err
	}
	return writeOutput(cmd.OutOrStdout(), draw.out, data)
}

// around is the part of g near the nodes that match focus.
func around(g *dependency.Graph, focus dependency.Pattern, depth int) (*dependency.Graph, error) {
	roots := matching(g, focus)
	if len(roots) > 0 {
		return g.Neighborhood(roots, depth), nil
	}

	err := fmt.Errorf("--focus %s: no resource matches", focus)
	// A kind without a "/" is read as a name, so show how to write it.
	entry := focus.String()
	if !strings.Contains(entry, "/") {
		if kind, parseErr := dependency.ParsePattern(entry + "/*"); parseErr == nil && len(matching(g, kind)) > 0 {
			err = fmt.Errorf("%w; for the kind, write --focus '%s/*'", err, entry)
		}
	}
	return nil, err
}

func matching(g *dependency.Graph, p dependency.Pattern) []dependency.Ref {
	var refs []dependency.Ref
	for _, n := range g.Nodes {
		if p.Matches(n.Ref) {
			refs = append(refs, n.Ref)
		}
	}
	return refs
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
		return []byte(dependency.GenerateJSON(g) + "\n"), nil
	}
	data, err := dependency.RenderImage(ctx, g, format)
	if err != nil {
		return nil, fmt.Errorf("failed to render %s: %w", format, err)
	}
	return data, nil
}
