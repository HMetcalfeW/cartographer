package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/cluster"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/filter"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

const (
	defaultNamespace = "default"
	// reasonForbidden is the cluster.Skipped reason for a refused list.
	reasonForbidden = "forbidden"
)

func newAnalyzeCmd(global *globalOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "analyze",
		Short: "Analyze Kubernetes manifests and generate a dependency graph",
		Example: `  cartographer analyze --input manifests.yaml
  cartographer analyze --input manifests.yaml --output-format svg --output-file graph.svg
  helm template ./chart | cartographer analyze --input /dev/stdin --output-format mermaid
  cartographer analyze --cluster --namespace prod --output-format json`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAnalyze(cmd, global.config)
		},
	}

	cmd.Flags().StringP("input", "i", "", "Path to Kubernetes YAML file")
	cmd.Flags().Bool("cluster", false, "Analyze resources from a live Kubernetes cluster")
	cmd.Flags().BoolP("all-namespaces", "A", false, "Fetch resources from all namespaces (requires --cluster)")
	cmd.Flags().String("namespace", "", "Namespace to query with --cluster; with --input, the namespace of objects that name none")
	cmd.Flags().String("output-format", "dot", "Output format: dot, mermaid, json, png, svg (default: dot)")
	cmd.Flags().String("output-file", "", "Output file path (required for png/svg formats)")
	return cmd
}

func runAnalyze(cmd *cobra.Command, configFile string) error {
	inputPath, _ := cmd.Flags().GetString("input")
	clusterMode, _ := cmd.Flags().GetBool("cluster")
	allNamespaces, _ := cmd.Flags().GetBool("all-namespaces")
	namespace, _ := cmd.Flags().GetString("namespace")
	outputFormat, _ := cmd.Flags().GetString("output-format")
	outputFile, _ := cmd.Flags().GetString("output-file")

	// Validate mutual exclusivity of input sources.
	sources := 0
	if inputPath != "" {
		sources++
	}
	if clusterMode {
		sources++
	}
	if sources == 0 {
		return usagef("no input source provided; specify --input or --cluster")
	}
	if sources > 1 {
		return usagef("--input and --cluster are mutually exclusive")
	}

	// -A only valid with --cluster.
	if allNamespaces && !clusterMode {
		return usagef("--all-namespaces can only be used with --cluster")
	}

	if namespace == "" {
		namespace = defaultNamespace
	}

	// Determine input source label for logging.
	source := "file"
	if clusterMode {
		source = "cluster"
	}
	logger := log.WithFields(log.Fields{
		"func":      "analyze",
		"source":    source,
		"namespace": namespace,
	})
	logger.Info("Starting analysis")

	cfg, err := loadConfig(configFile)
	if err != nil {
		return err
	}

	var objs []*unstructured.Unstructured

	switch {
	case clusterMode:
		opts := cluster.Options{Namespace: namespace}
		if allNamespaces {
			opts = cluster.Options{AllNamespaces: true}
		}
		objs, err = readCluster(cmd.Context(), cfg.Cluster, opts)
		if err != nil {
			return err
		}

	default:
		k8sManifests, err := loadManifests(inputPath)
		if err != nil {
			return err
		}

		objs, err = parser.ParseYAML(k8sManifests)
		if err != nil {
			return fmt.Errorf("failed to parse YAML content: %w", err)
		}
	}

	logger.WithField("count", len(objs)).Info("Loaded resources")

	// Apply config-driven exclusion filters.
	beforeFilter := len(objs)
	objs = excludeObjects(objs, namespace, cfg.Exclude.Kinds, cfg.Exclude.Names)
	if excluded := beforeFilter - len(objs); excluded > 0 {
		logger.WithFields(log.Fields{
			"before":   beforeFilter,
			"after":    len(objs),
			"excluded": excluded,
		}).Info("Applied exclusion filters")
	}

	g := dependency.Build(objs, dependency.Options{DefaultNamespace: namespace, ExcludeKinds: cfg.Exclude.Kinds})
	logger.WithField("nodes", len(g.Connected())).Info("Built dependency graph")
	if len(g.Edges) == 0 {
		logger.Warn("No dependencies found; the graph is empty")
	}

	return writeOutput(cmd, g, outputFormat, outputFile)
}

// readCluster returns the objects of the configured cluster and warns about the
// types that could not be listed.
func readCluster(ctx context.Context, cfg clusterConfig, opts cluster.Options) ([]*unstructured.Unstructured, error) {
	conn, err := cluster.Connect(cfg.Kubeconfig, cfg.Context)
	if err != nil {
		return nil, fmt.Errorf("failed to create cluster client: %w", err)
	}

	result, err := cluster.Fetch(ctx, conn.Client, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch cluster resources: %w", err)
	}
	warnSkipped(result.Skipped, opts.Namespace)
	return result.Objects, nil
}

// warnSkipped tells the user which resource types the graph lacks. namespace is
// the one that was read, or "" for all of them.
func warnSkipped(skipped []cluster.Skipped, namespace string) {
	if len(skipped) == 0 {
		return
	}

	summary := make([]string, len(skipped))
	for i, s := range skipped {
		// The guess gives the resource name of every kind that is listed.
		plural, _ := meta.UnsafeGuessKindToResource(s.Kind.WithVersion(""))
		summary[i] = fmt.Sprintf("%s (%s)", plural.Resource, s.Reason)

		logger := log.WithFields(log.Fields{"func": "warnSkipped", "resource": plural.GroupResource().String()})
		if s.Reason == reasonForbidden {
			logger.WithField("namespace", namespace).Warn("Not permitted to list resource type")
			continue
		}
		logger.WithField("error", s.Err).Warn("Failed to list resource type")
	}
	log.WithFields(log.Fields{"func": "warnSkipped", "skipped": len(summary)}).
		Warnf("Graph is incomplete, skipped resource types: [%s]", strings.Join(summary, ", "))
}

// excludeObjects applies the configured exclusions to the namespace that each
// node ID shows, so that "default/Deployment/web" also matches an object that
// wrote no namespace.
func excludeObjects(objs []*unstructured.Unstructured, namespace string, kinds, names []string) []*unstructured.Unstructured {
	shown := make([]*unstructured.Unstructured, len(objs))
	original := make(map[*unstructured.Unstructured]*unstructured.Unstructured, len(objs))
	for i, obj := range objs {
		shown[i] = obj
		if ns := dependency.RefOf(obj, namespace).Namespace; ns != obj.GetNamespace() {
			shown[i] = obj.DeepCopy()
			shown[i].SetNamespace(ns)
		}
		original[shown[i]] = obj
	}

	var kept []*unstructured.Unstructured
	for _, obj := range filter.Apply(shown, kinds, names) {
		kept = append(kept, original[obj])
	}
	return kept
}

// loadManifests reads YAML from a file.
func loadManifests(inputPath string) ([]byte, error) {
	log.WithFields(log.Fields{
		"func": "loadManifests",
		"path": inputPath,
	}).Debug("Reading YAML file")
	data, err := os.ReadFile(inputPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read input file: %w", err)
	}
	return data, nil
}

// writeOutput dispatches to the appropriate output format handler.
func writeOutput(cmd *cobra.Command, g *dependency.Graph, format, outputFile string) error {
	log.WithFields(log.Fields{
		"func":   "writeOutput",
		"format": format,
	}).Debug("Generating output")

	switch format {
	case "dot":
		return writeTextOutput(cmd, dependency.GenerateDOT(g), outputFile, "DOT")
	case "mermaid":
		return writeTextOutput(cmd, dependency.GenerateMermaid(g), outputFile, "Mermaid")
	case "json":
		return writeTextOutput(cmd, dependency.GenerateJSON(g), outputFile, "JSON")
	case "png", "svg":
		if outputFile == "" {
			return usagef("--output-file is required for %s format (binary data cannot be printed to stdout)", format)
		}
		imageData, err := dependency.RenderImage(cmd.Context(), g, format)
		if err != nil {
			return fmt.Errorf("failed to render %s: %w", format, err)
		}
		if err := os.WriteFile(outputFile, imageData, 0644); err != nil {
			return fmt.Errorf("failed to write %s output: %w", format, err)
		}
		log.WithFields(log.Fields{
			"func":   "writeOutput",
			"format": format,
			"path":   outputFile,
			"bytes":  len(imageData),
		}).Debug("Image file saved")
		return nil
	default:
		return usagef("unknown output format: %s", format)
	}
}

// writeTextOutput writes text content to stdout or a file.
func writeTextOutput(cmd *cobra.Command, content, outputFile, label string) error {
	if outputFile == "" {
		log.WithField("func", "writeOutput").Debug("Writing to stdout")
		_, err := fmt.Fprintln(cmd.OutOrStdout(), content)
		return err
	}
	if err := os.WriteFile(outputFile, []byte(content), 0644); err != nil {
		return fmt.Errorf("failed to write %s output: %w", label, err)
	}
	log.WithFields(log.Fields{
		"func": "writeOutput",
		"path": outputFile,
		"type": label,
	}).Debug("File saved")
	return nil
}
