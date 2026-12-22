package cmd

import (
	"context"
	"fmt"
	"os"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/cluster"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/filter"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

const DefaultNamespace = "default"

// AnalyzeCmd represents the analyze subcommand.
var AnalyzeCmd = &cobra.Command{
	Use:   "analyze",
	Short: "Analyze Kubernetes manifests and generate a dependency graph",
	RunE: func(cmd *cobra.Command, args []string) error {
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
			return fmt.Errorf("no input source provided; specify --input or --cluster")
		}
		if sources > 1 {
			return fmt.Errorf("--input and --cluster are mutually exclusive")
		}

		// -A only valid with --cluster.
		if allNamespaces && !clusterMode {
			return fmt.Errorf("--all-namespaces can only be used with --cluster")
		}

		if namespace == "" {
			namespace = DefaultNamespace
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

		var objs []*unstructured.Unstructured

		switch {
		case clusterMode:
			kubeconfigPath := viper.GetString("cluster.kubeconfig")
			contextName := viper.GetString("cluster.context")

			client, err := cluster.NewClient(kubeconfigPath, contextName)
			if err != nil {
				return fmt.Errorf("failed to create cluster client: %w", err)
			}

			objs, err = cluster.FetchResources(context.Background(), client, namespace, allNamespaces)
			if err != nil {
				return fmt.Errorf("failed to fetch cluster resources: %w", err)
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
		excludeKinds := viper.GetStringSlice("exclude.kinds")
		objs = excludeObjects(objs, namespace, excludeKinds, viper.GetStringSlice("exclude.names"))
		if excluded := beforeFilter - len(objs); excluded > 0 {
			logger.WithFields(log.Fields{
				"before":   beforeFilter,
				"after":    len(objs),
				"excluded": excluded,
			}).Info("Applied exclusion filters")
		}

		g := dependency.Build(objs, dependency.Options{DefaultNamespace: namespace, ExcludeKinds: excludeKinds})
		logger.WithField("nodes", len(g.Connected())).Info("Built dependency graph")
		if len(g.Edges) == 0 {
			logger.Warn("No dependencies found; the graph is empty")
		}

		return writeOutput(cmd, g, outputFormat, outputFile)
	},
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
			return fmt.Errorf("--output-file is required for %s format (binary data cannot be printed to stdout)", format)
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
		return fmt.Errorf("unknown output format: %s", format)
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

func init() {
	AnalyzeCmd.Flags().StringP("input", "i", "", "Path to Kubernetes YAML file")
	AnalyzeCmd.Flags().Bool("cluster", false, "Analyze resources from a live Kubernetes cluster")
	AnalyzeCmd.Flags().BoolP("all-namespaces", "A", false, "Fetch resources from all namespaces (requires --cluster)")
	AnalyzeCmd.Flags().String("namespace", "", "Namespace to query with --cluster; with --input, the namespace of objects that name none")
	AnalyzeCmd.Flags().String("output-format", "dot", "Output format: dot, mermaid, json, png, svg (default: dot)")
	AnalyzeCmd.Flags().String("output-file", "", "Output file path (required for png/svg formats)")
}
