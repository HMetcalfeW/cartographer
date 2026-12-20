package cmd_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"testing"

	"github.com/HMetcalfeW/cartographer/cmd"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// multiResourceYAML provides a realistic manifest with edges for integration tests.
const multiResourceYAML = `
apiVersion: v1
kind: Secret
metadata:
  name: db-creds
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  labels:
    app: web
spec:
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      containers:
        - name: web
          image: nginx
          env:
            - name: DB_PASS
              valueFrom:
                secretKeyRef:
                  name: db-creds
                  key: password
---
apiVersion: v1
kind: Service
metadata:
  name: web-svc
spec:
  selector:
    app: web
  ports:
    - port: 80
`

// writeTestInput creates a temp YAML file and returns its path. The caller
// must defer removal.
func writeTestInput(t *testing.T, content string) string {
	t.Helper()
	f, err := os.CreateTemp("", "analyze-test-*.yaml")
	require.NoError(t, err)
	_, err = f.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, f.Close())
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	return f.Name()
}

// tempOutputPath returns a path for a temp output file. The caller should
// defer removal.
func tempOutputPath(t *testing.T, pattern string) string {
	t.Helper()
	f, err := os.CreateTemp("", pattern)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	return f.Name()
}

func graphvizAvailable() bool {
	_, err := exec.LookPath("dot")
	return err == nil
}

func TestAnalyzeCommand_NoInputOrChart(t *testing.T) {
	root := cmd.RootCmd
	root.SetArgs([]string{"analyze"})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.Error(t, err, "expected error when no input source is provided")
	assert.Contains(t, err.Error(), "no input source provided")
}

func TestAnalyzeCommand_WithInput(t *testing.T) {
	inputPath := writeTestInput(t, `
apiVersion: v1
kind: Pod
metadata:
  name: test-pod
`)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err, "expected no error when input file is provided")
}

func TestAnalyzeCommand_MermaidStdout(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "mermaid"})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "graph LR")
	assert.Contains(t, output, "-->")
}

func TestAnalyzeCommand_MermaidFile(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)
	outputPath := tempOutputPath(t, "mermaid-*.md")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "mermaid", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "graph LR")
	assert.Contains(t, string(data), "-->")
}

func TestAnalyzeCommand_JSONStdout(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "json", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, `"nodes"`)
	assert.Contains(t, output, `"edges"`)

	// Verify it's valid JSON.
	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal([]byte(output), &graph), "output must be valid JSON")
	assert.Greater(t, len(graph.Nodes), 0, "should have nodes")
	assert.Greater(t, len(graph.Edges), 0, "should have edges")
}

func TestAnalyzeCommand_JSONFile(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)
	outputPath := tempOutputPath(t, "output-*.json")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "json", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal(data, &graph), "file must contain valid JSON")
	assert.Greater(t, len(graph.Nodes), 0)
}

func TestAnalyzeCommand_PNGFile(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping PNG integration test")
	}
	inputPath := writeTestInput(t, multiResourceYAML)
	outputPath := tempOutputPath(t, "output-*.png")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "png", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	require.True(t, len(data) > 4, "PNG file should not be empty")
	// PNG magic bytes: 0x89 0x50 0x4E 0x47
	assert.Equal(t, byte(0x89), data[0])
	assert.Equal(t, byte(0x50), data[1])
	assert.Equal(t, byte(0x4E), data[2])
	assert.Equal(t, byte(0x47), data[3])
}

func TestAnalyzeCommand_SVGFile(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping SVG integration test")
	}
	inputPath := writeTestInput(t, multiResourceYAML)
	outputPath := tempOutputPath(t, "output-*.svg")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "svg", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "<svg")
	assert.Contains(t, string(data), "</svg>")
}

// matchExpressionsYAML provides a manifest exercising matchExpressions for CLI integration tests.
const matchExpressionsYAML = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  labels:
    app.kubernetes.io/name: myapp
    app.kubernetes.io/component: frontend
    env: prod
spec:
  template:
    metadata:
      labels:
        app.kubernetes.io/name: myapp
        app.kubernetes.io/component: frontend
        env: prod
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  labels:
    app.kubernetes.io/name: myapp
    app.kubernetes.io/component: backend
    env: prod
spec:
  template:
    metadata:
      labels:
        app.kubernetes.io/name: myapp
        app.kubernetes.io/component: backend
        env: prod
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: worker
  labels:
    app.kubernetes.io/name: myapp
    app.kubernetes.io/component: worker
    env: staging
spec:
  template:
    metadata:
      labels:
        app.kubernetes.io/name: myapp
        app.kubernetes.io/component: worker
        env: staging
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: prod-only
spec:
  podSelector:
    matchExpressions:
      - key: env
        operator: In
        values: [prod]
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: backend-pdb
spec:
  minAvailable: 1
  selector:
    matchLabels:
      app.kubernetes.io/component: backend
    matchExpressions:
      - key: env
        operator: NotIn
        values: [staging]
`

func TestAnalyzeCommand_MatchExpressions(t *testing.T) {
	inputPath := writeTestInput(t, matchExpressionsYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "json", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal([]byte(output), &graph), "output must be valid JSON")

	// Build a set of edges for easy lookup
	edgeSet := make(map[string]string)
	for _, e := range graph.Edges {
		edgeSet[e.From+"|"+e.To] = e.Reason
	}

	// NetworkPolicy/prod-only should have podSelector edges to web and api
	assert.Equal(t, "podSelector", edgeSet["NetworkPolicy/prod-only|Deployment/web"])
	assert.Equal(t, "podSelector", edgeSet["NetworkPolicy/prod-only|Deployment/api"])
	_, hasWorker := edgeSet["NetworkPolicy/prod-only|Deployment/worker"]
	assert.False(t, hasWorker, "worker is env=staging, should not match In [prod]")

	// PDB/backend-pdb should match only api (component=backend AND env NotIn [staging])
	assert.Equal(t, "pdbSelector", edgeSet["PodDisruptionBudget/backend-pdb|Deployment/api"])
	_, hasWeb := edgeSet["PodDisruptionBudget/backend-pdb|Deployment/web"]
	assert.False(t, hasWeb, "web is frontend, not backend")
	_, hasWorkerPdb := edgeSet["PodDisruptionBudget/backend-pdb|Deployment/worker"]
	assert.False(t, hasWorkerPdb, "worker is staging, excluded by NotIn")
}

func TestAnalyzeCommand_MatchExpressions_MermaidStdout(t *testing.T) {
	inputPath := writeTestInput(t, matchExpressionsYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "mermaid"})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "graph LR")
	// Verify matchExpressions-derived edges appear in the Mermaid output
	assert.Contains(t, output, "NetworkPolicy/prod-only")
	assert.Contains(t, output, "Deployment/web")
	assert.Contains(t, output, "PodDisruptionBudget/backend-pdb")
	assert.Contains(t, output, "-->")
}

func TestAnalyzeCommand_MatchExpressions_DOTStdout(t *testing.T) {
	inputPath := writeTestInput(t, matchExpressionsYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "dot"})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "digraph G {")
	assert.Contains(t, output, `"NetworkPolicy/prod-only" -> "Deployment/web"`)
	assert.Contains(t, output, `"NetworkPolicy/prod-only" -> "Deployment/api"`)
	assert.Contains(t, output, `"PodDisruptionBudget/backend-pdb" -> "Deployment/api"`)
	// worker should NOT appear as a target of prod-only
	assert.NotContains(t, output, `"NetworkPolicy/prod-only" -> "Deployment/worker"`)
}

func TestAnalyzeCommand_MatchExpressions_PNGFile(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping PNG integration test")
	}
	inputPath := writeTestInput(t, matchExpressionsYAML)
	outputPath := tempOutputPath(t, "matchexpr-*.png")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "png", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	require.True(t, len(data) > 4, "PNG file should not be empty")
	// PNG magic bytes
	assert.Equal(t, byte(0x89), data[0])
	assert.Equal(t, byte(0x50), data[1])
	assert.Equal(t, byte(0x4E), data[2])
	assert.Equal(t, byte(0x47), data[3])
}

func TestAnalyzeCommand_MatchExpressions_SVGFile(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping SVG integration test")
	}
	inputPath := writeTestInput(t, matchExpressionsYAML)
	outputPath := tempOutputPath(t, "matchexpr-*.svg")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "svg", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "<svg")
	assert.Contains(t, string(data), "</svg>")
}

func TestAnalyzeCommand_BadInputFile(t *testing.T) {
	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", "/tmp/nonexistent-file-xyz.yaml"})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read input file")
}

func TestAnalyzeCommand_UnknownFormat(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "invalid-format"})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown output format")
}

func TestAnalyzeCommand_DOTStdout(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "dot", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "digraph G {")
	assert.Contains(t, output, "->")
}

func TestAnalyzeCommand_DOTFile(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)
	outputPath := tempOutputPath(t, "dot-*.dot")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "dot", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "digraph G {")
}

func TestAnalyzeCommand_SVGRequiresOutputFile(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "svg", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--output-file is required")
}

func TestAnalyzeCommand_PNGRequiresOutputFile(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "png", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--output-file is required")
}

// rbacYAML provides a manifest exercising RBAC resources for CLI integration tests.
const rbacYAML = `
apiVersion: v1
kind: ServiceAccount
metadata:
  name: app-sa
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: app-role
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: app-binding
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: app-role
subjects:
  - kind: ServiceAccount
    name: app-sa
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: cluster-reader
rules:
  - apiGroups: [""]
    resources: ["nodes"]
    verbs: ["get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: cluster-binding
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: cluster-reader
subjects:
  - kind: ServiceAccount
    name: app-sa
`

func TestAnalyzeCommand_RBAC_JSON(t *testing.T) {
	inputPath := writeTestInput(t, rbacYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "json", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal(buf.Bytes(), &graph))

	edgeSet := map[string]string{}
	for _, e := range graph.Edges {
		edgeSet[e.From+"|"+e.To] = e.Reason
	}

	assert.Equal(t, "roleRef", edgeSet["RoleBinding/app-binding|Role/app-role"])
	assert.Equal(t, "subject", edgeSet["RoleBinding/app-binding|ServiceAccount/app-sa"])
	assert.Equal(t, "roleRef", edgeSet["ClusterRoleBinding/cluster-binding|ClusterRole/cluster-reader"])
	assert.Equal(t, "subject", edgeSet["ClusterRoleBinding/cluster-binding|ServiceAccount/app-sa"])
}

func TestAnalyzeCommand_RBAC_DOT(t *testing.T) {
	inputPath := writeTestInput(t, rbacYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "dot", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, `"RoleBinding/app-binding" -> "Role/app-role"`)
	assert.Contains(t, output, `"RoleBinding/app-binding" -> "ServiceAccount/app-sa"`)
	assert.Contains(t, output, `"ClusterRoleBinding/cluster-binding" -> "ClusterRole/cluster-reader"`)
}

func TestAnalyzeCommand_RBAC_Mermaid(t *testing.T) {
	inputPath := writeTestInput(t, rbacYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "mermaid", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "graph LR")
	assert.Contains(t, output, "RoleBinding/app-binding")
	assert.Contains(t, output, "Role/app-role")
	assert.Contains(t, output, "ClusterRoleBinding/cluster-binding")
}

func TestAnalyzeCommand_RBAC_PNG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed")
	}
	inputPath := writeTestInput(t, rbacYAML)
	outputPath := tempOutputPath(t, "rbac-*.png")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "png", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	require.True(t, len(data) > 4)
	assert.Equal(t, byte(0x89), data[0]) // PNG magic
}

// clusteringYAML exercises all 6 resource categories for subgraph clustering.
const clusteringYAML = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  labels:
    app: web
spec:
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      serviceAccountName: app-sa
      containers:
        - name: web
          image: nginx
          env:
            - name: DB_PASS
              valueFrom:
                secretKeyRef:
                  name: db-creds
                  key: password
---
apiVersion: v1
kind: Secret
metadata:
  name: db-creds
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: app-sa
---
apiVersion: v1
kind: Service
metadata:
  name: web-svc
spec:
  selector:
    app: web
  ports:
    - port: 80
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: app-role
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: app-binding
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: app-role
subjects:
  - kind: ServiceAccount
    name: app-sa
---
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: web-hpa
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: web
  minReplicas: 1
  maxReplicas: 5
`

func TestAnalyzeCommand_Clustering_JSON(t *testing.T) {
	inputPath := writeTestInput(t, clusteringYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "json", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal(buf.Bytes(), &graph))

	groupByID := make(map[string]string)
	for _, node := range graph.Nodes {
		groupByID[node.ID] = node.Group
	}

	assert.Equal(t, "workloads", groupByID["Deployment/web"])
	assert.Equal(t, "config", groupByID["Secret/db-creds"])
	assert.Equal(t, "rbac", groupByID["ServiceAccount/app-sa"])
	assert.Equal(t, "rbac", groupByID["Role/app-role"])
	assert.Equal(t, "rbac", groupByID["RoleBinding/app-binding"])
	assert.Equal(t, "networking", groupByID["Service/web-svc"])
	assert.Equal(t, "autoscaling", groupByID["HorizontalPodAutoscaler/web-hpa"])
}

func TestAnalyzeCommand_Clustering_DOT(t *testing.T) {
	inputPath := writeTestInput(t, clusteringYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "dot", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	// Nodes should be color-coded, not in subgraph clusters
	assert.Contains(t, output, `"Deployment/web" [fillcolor=`)
	assert.Contains(t, output, `"Service/web-svc" [fillcolor=`)
	assert.Contains(t, output, `"Secret/db-creds" [fillcolor=`)
	assert.NotContains(t, output, "subgraph cluster_workloads")
}

func TestAnalyzeCommand_Clustering_Mermaid(t *testing.T) {
	inputPath := writeTestInput(t, clusteringYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "mermaid", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	output := buf.String()
	assert.NotContains(t, output, "subgraph")
	assert.Contains(t, output, "classDef workloads fill:#DAEEF3")
	assert.Contains(t, output, "classDef networking fill:#E2EFDA")
	assert.Contains(t, output, "classDef config fill:#FFF2CC")
	assert.Contains(t, output, "classDef rbac fill:#E2D9F3")
	assert.Contains(t, output, "classDef autoscaling fill:#FCE4D6")
}

func TestAnalyzeCommand_RBAC_SVG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed")
	}
	inputPath := writeTestInput(t, rbacYAML)
	outputPath := tempOutputPath(t, "rbac-*.svg")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "svg", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "<svg")
}

func TestAnalyzeCommand_MutualExclusivity(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--cluster"})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mutually exclusive")
}

func TestAnalyzeCommand_AllNamespacesWithoutCluster(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--cluster=false", "-A"})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--all-namespaces can only be used with --cluster")
}

func TestAnalyzeCommand_FilterExcludesKinds(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	viper.Set("exclude.kinds", []string{"Service"})
	t.Cleanup(func() { viper.Set("exclude.kinds", []string{}) })

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--cluster=false", "--all-namespaces=false", "--output-format", "json", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal(buf.Bytes(), &graph))

	for _, node := range graph.Nodes {
		assert.NotEqual(t, "Service/web-svc", node.ID, "Service should be excluded by kind filter")
	}
}

func TestAnalyzeCommand_FilterExcludesNames(t *testing.T) {
	inputPath := writeTestInput(t, multiResourceYAML)

	viper.Set("exclude.names", []string{"web-svc"})
	t.Cleanup(func() { viper.Set("exclude.names", []string{}) })

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--cluster=false", "--all-namespaces=false", "--output-format", "json", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.NoError(t, err)

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal(buf.Bytes(), &graph))

	for _, node := range graph.Nodes {
		assert.NotEqual(t, "Service/web-svc", node.ID, "web-svc should be excluded by name filter")
	}
}

// listInputYAML mimics `kubectl get deploy,cm -o yaml`: a single kind: List
// whose Deployment references a ConfigMap through envFrom.
const listInputYAML = `
apiVersion: v1
kind: List
metadata:
  resourceVersion: ""
items:
  - apiVersion: apps/v1
    kind: Deployment
    metadata:
      name: web
    spec:
      selector:
        matchLabels:
          app: web
      template:
        metadata:
          labels:
            app: web
        spec:
          containers:
            - name: web
              image: nginx
              envFrom:
                - configMapRef:
                    name: web-config
  - apiVersion: v1
    kind: ConfigMap
    metadata:
      name: web-config
    data:
      key: value
`

// brokenSecondDocYAML has a valid first document and an unparseable second.
const brokenSecondDocYAML = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: ok
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: [unclosed
`

func TestAnalyzeCommand_ListInput_JSON(t *testing.T) {
	inputPath := writeTestInput(t, listInputYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "json", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	require.NoError(t, root.Execute())

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal(buf.Bytes(), &graph))

	ids := make([]string, 0, len(graph.Nodes))
	for _, n := range graph.Nodes {
		ids = append(ids, n.ID)
	}
	assert.ElementsMatch(t, []string{"Deployment/web", "ConfigMap/web-config"}, ids)
	assert.NotContains(t, ids, "List/")

	require.Len(t, graph.Edges, 1)
	assert.Equal(t, "Deployment/web", graph.Edges[0].From)
	assert.Equal(t, "ConfigMap/web-config", graph.Edges[0].To)
}

func TestAnalyzeCommand_ListInput_DOT(t *testing.T) {
	inputPath := writeTestInput(t, listInputYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "dot", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	require.NoError(t, root.Execute())

	output := buf.String()
	assert.Contains(t, output, `"Deployment/web" -> "ConfigMap/web-config"`)
	assert.NotContains(t, output, `"List/`)
}

func TestAnalyzeCommand_ListInput_Mermaid(t *testing.T) {
	inputPath := writeTestInput(t, listInputYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "mermaid", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	require.NoError(t, root.Execute())

	output := buf.String()
	assert.Contains(t, output, "graph LR")
	assert.Contains(t, output, "Deployment/web")
	assert.Contains(t, output, "ConfigMap/web-config")
	assert.Contains(t, output, "-->")
	assert.NotContains(t, output, "List/")
}

func TestAnalyzeCommand_ListInput_PNG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping PNG integration test")
	}
	inputPath := writeTestInput(t, listInputYAML)
	outputPath := tempOutputPath(t, "list-*.png")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "png", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	require.NoError(t, root.Execute())

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	require.Greater(t, len(data), 4, "PNG file should not be empty")
	assert.Equal(t, []byte{0x89, 0x50, 0x4E, 0x47}, data[:4])
}

func TestAnalyzeCommand_ListInput_SVG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping SVG integration test")
	}
	inputPath := writeTestInput(t, listInputYAML)
	outputPath := tempOutputPath(t, "list-*.svg")

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "svg", "--output-file", outputPath})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	require.NoError(t, root.Execute())

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	svg := string(data)
	assert.Contains(t, svg, "<svg")
	assert.Contains(t, svg, "Deployment/web")
	// Graphviz escapes "-" as &#45; in SVG titles.
	assert.Contains(t, svg, "<title>Deployment/web&#45;&gt;ConfigMap/web&#45;config</title>")
}

func TestAnalyzeCommand_BrokenSecondDocument(t *testing.T) {
	inputPath := writeTestInput(t, brokenSecondDocYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", "json", "--output-file", ""})

	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)

	err := root.Execute()
	require.Error(t, err)
	assert.ErrorContains(t, err, "document 2")
}
