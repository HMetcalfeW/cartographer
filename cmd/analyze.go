package cmd

import (
	"context"
	"fmt"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

func newAnalyzeCmd(global *globalOptions) *cobra.Command {
	opts := &inputOptions{}
	cmd := &cobra.Command{
		Use:   "analyze [PATH | -]",
		Short: "Analyze Kubernetes manifests and generate a dependency graph",
		Long: `Analyze Kubernetes manifests and generate a dependency graph.

PATH is a manifest file or a directory of them. Without it, or with "-", the
manifests are read from stdin.`,
		Example: `  cartographer analyze manifests.yaml
  cartographer analyze ./manifests --output-format svg --output-file graph.svg
  helm template ./chart | cartographer analyze - --output-format mermaid
  cartographer analyze --cluster --namespace prod --output-format json`,
		Args: pathArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := ""
			if len(args) > 0 {
				path = args[0]
			}
			return runAnalyze(cmd, global, opts, path)
		},
	}

	opts.addFlags(cmd)
	cmd.Flags().String("output-format", "dot", "Output format: dot, mermaid, json, png, svg (default: dot)")
	cmd.Flags().String("output-file", "", "Output file path (required for png/svg formats)")
	return cmd
}

func runAnalyze(cmd *cobra.Command, global *globalOptions, opts *inputOptions, path string) error {
	format, _ := cmd.Flags().GetString("output-format")
	outputFile, _ := cmd.Flags().GetString("output-file")

	if err := opts.validate(path); err != nil {
		return err
	}
	if err := validateOutput(format, outputFile); err != nil {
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
	logger.WithField("nodes", len(g.Connected())).Info("Built dependency graph")
	if len(g.Edges) == 0 {
		logger.Warn("No dependencies found; the graph is empty")
	}

	data, err := render(cmd.Context(), g, format)
	if err != nil {
		return err
	}
	// Text on stdout ends with a newline; a file holds the graph alone.
	if outputFile == "" {
		data = append(data, '\n')
	}
	return writeOutput(cmd.OutOrStdout(), outputFile, data)
}

// validateOutput rejects a format that cannot be written as asked.
func validateOutput(format, outputFile string) error {
	switch format {
	case "dot", "mermaid", "json":
		return nil
	case "png", "svg":
		if outputFile == "" {
			return usagef("--output-file is required for %s format (binary data cannot be printed to stdout)", format)
		}
		return nil
	default:
		return usagef("unknown output format: %s", format)
	}
}

// render draws g in a format that validateOutput accepts.
func render(ctx context.Context, g *dependency.Graph, format string) ([]byte, error) {
	switch format {
	case "dot":
		return []byte(dependency.GenerateDOT(g)), nil
	case "mermaid":
		return []byte(dependency.GenerateMermaid(g)), nil
	case "json":
		return []byte(dependency.GenerateJSON(g)), nil
	}
	data, err := dependency.RenderImage(ctx, g, format)
	if err != nil {
		return nil, fmt.Errorf("failed to render %s: %w", format, err)
	}
	return data, nil
}
