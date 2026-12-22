package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// documentYAML has a namespaced and a cluster-scoped built-in, a custom kind
	// named like a built-in one, two references to what is not declared and an
	// optional and a required reason.
	documentYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          envFrom:
            - secretRef: {name: api-creds}
            - configMapRef: {name: api-flags, optional: true}
---
apiVersion: v1
kind: Secret
metadata: {name: api-creds, namespace: shop}
---
apiVersion: serving.knative.dev/v1
kind: Service
metadata:
  name: api
  namespace: shop
  ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: api, uid: "1"}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: read}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
`

	wholeDocument = `{
  "schemaVersion": 1,
  "nodes": [
    {"id": "ClusterRole/view", "kind": "ClusterRole", "apiGroup": "rbac.authorization.k8s.io",
     "namespace": "", "name": "view", "category": "rbac", "declared": false},
    {"id": "ClusterRoleBinding/read", "kind": "ClusterRoleBinding", "apiGroup": "rbac.authorization.k8s.io",
     "namespace": "", "name": "read", "category": "rbac", "declared": true},
    {"id": "shop/ConfigMap/api-flags", "kind": "ConfigMap", "apiGroup": "",
     "namespace": "shop", "name": "api-flags", "category": "config", "declared": false},
    {"id": "shop/Deployment/api", "kind": "Deployment", "apiGroup": "apps",
     "namespace": "shop", "name": "api", "category": "workloads", "declared": true},
    {"id": "shop/Secret/api-creds", "kind": "Secret", "apiGroup": "",
     "namespace": "shop", "name": "api-creds", "category": "config", "declared": true},
    {"id": "shop/Service.serving.knative.dev/api", "kind": "Service", "apiGroup": "serving.knative.dev",
     "namespace": "shop", "name": "api", "category": "networking", "declared": true}
  ],
  "edges": [
    {"from": "ClusterRoleBinding/read", "to": "ClusterRole/view", "reason": "roleRef", "optional": false},
    {"from": "shop/Deployment/api", "to": "shop/ConfigMap/api-flags", "reason": "envFrom", "optional": true},
    {"from": "shop/Deployment/api", "to": "shop/Secret/api-creds", "reason": "envFrom", "optional": false},
    {"from": "shop/Deployment/api", "to": "shop/Service.serving.knative.dev/api", "reason": "ownerRef", "optional": false}
  ]
}`

	focusedDocument = `{
  "schemaVersion": 1,
  "nodes": [
    {"id": "shop/Deployment/api", "kind": "Deployment", "apiGroup": "apps",
     "namespace": "shop", "name": "api", "category": "workloads", "declared": true},
    {"id": "shop/Secret/api-creds", "kind": "Secret", "apiGroup": "",
     "namespace": "shop", "name": "api-creds", "category": "config", "declared": true}
  ],
  "edges": [
    {"from": "shop/Deployment/api", "to": "shop/Secret/api-creds", "reason": "envFrom", "optional": false}
  ]
}`
)

func TestAnalyzeCommand_Document_JSON(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		args []string
		want string
	}{
		{name: "whole", yaml: documentYAML, want: wholeDocument},
		{name: "focus", yaml: documentYAML, args: []string{"--focus", "Secret/api-creds"}, want: focusedDocument},
		{name: "empty", yaml: lonelyYAML, want: `{"schemaVersion": 1, "nodes": [], "edges": []}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"analyze", writeTestInput(t, tt.yaml), "-o", "json"}, tt.args...)
			file := filepath.Join(t.TempDir(), "graph.json")

			code, stdout, stderr := run(t, "", args...)
			require.Equal(t, 0, code, stderr)
			fileCode, fileStdout, fileStderr := run(t, "", append(args, "--out", file)...)
			require.Equal(t, 0, fileCode, fileStderr)
			written, err := os.ReadFile(file)
			require.NoError(t, err)

			assert.JSONEq(t, tt.want, stdout)
			assert.NotContains(t, stdout, `"group"`)
			assert.True(t, strings.HasSuffix(stdout, "}\n"), "want one final newline: %q", stdout)
			assert.Empty(t, fileStdout)
			assert.Equal(t, stdout, string(written))
		})
	}
}

// A name in a manifest must not reach the terminal as a control sequence.
func TestCommands_UnprintableNames_JSON(t *testing.T) {
	const (
		manifest = `
apiVersion: v1
kind: Pod
metadata: {name: web, namespace: shop}
spec:
  volumes:
    - {name: a, secret: {secretName: "a\x7fb\u009bc\u202ed\U000e0001 é 日本"}}
`
		name = "a\x7fb\u009bc\u202ed\U000e0001 é 日本"
		// written is the name as both documents hold it.
		written = `a\u007fb\u009bc\u202ed\udb40\udc01 é 日本`
	)

	t.Run("analyze", func(t *testing.T) {
		code, stdout, stderr := run(t, manifest, "analyze", "-", "-o", "json")

		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, `"name": "`+written+`"`)
		var graph struct{ Nodes []struct{ Name string } }
		require.NoError(t, json.Unmarshal([]byte(stdout), &graph))
		require.Len(t, graph.Nodes, 2)
		assert.Equal(t, name, graph.Nodes[1].Name)
	})

	t.Run("check", func(t *testing.T) {
		code, stdout, stderr := run(t, manifest, "check", "-", "-o", "json")

		require.Equal(t, 1, code, stderr)
		assert.Contains(t, stdout, `"to": "shop/Secret/`+written+`"`)
		var report struct{ Findings []struct{ To string } }
		require.NoError(t, json.Unmarshal([]byte(stdout), &report))
		require.Len(t, report.Findings, 1)
		assert.Equal(t, "shop/Secret/"+name, report.Findings[0].To)
	})
}
