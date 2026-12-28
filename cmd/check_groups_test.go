package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	groupsVPA = `
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata: {name: v}
spec: {targetRef: {apiVersion: apps/v1, kind: Deployment, name: web}}
`
	groupsDeployment = `
apiVersion: extensions/v1beta1
kind: Deployment
metadata: {name: web, namespace: prod}
`
	groupsYAML    = groupsVPA + "---" + groupsDeployment
	groupsMissing = "default/VerticalPodAutoscaler/v -> default/Deployment/web (targetRef)"
)

func TestCheckCommand_Groups(t *testing.T) {
	// With nothing broken and nothing skipped, check prints nothing as text.
	whole := wantReport{}
	custom := strings.Replace(groupsYAML, "extensions/v1beta1", "example.com/v1", 1)
	referenceOnly := strings.Replace(groupsVPA, "{name: v}", "{name: v, namespace: prod}", 1) + "---" +
		strings.Replace(groupsDeployment, ", namespace: prod", "", 1)

	tests := []struct {
		name  string
		stdin string
		want  wantReport
	}{
		{name: "a namespace on the target only", stdin: groupsYAML, want: whole},
		{name: "a namespace on the reference only", stdin: referenceOnly, want: whole},
		{name: "a custom kind of that name", stdin: custom, want: wantReport{
			found: []string{groupsMissing}, summary: "1 broken reference", line: 2,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCheck(t, tt.stdin, tt.want)

			t.Run(formatGitHub, func(t *testing.T) {
				code, stdout, stderr := run(t, tt.stdin, "check", "-o", formatGitHub)

				assert.Equal(t, tt.want.code(), code, stderr)
				assert.Equal(t, len(tt.want.found), strings.Count(stdout, "::error"), stdout)
			})
		})
	}
}

func TestAnalyzeCommand_Groups_EveryFormat(t *testing.T) {
	const (
		from = "default/VerticalPodAutoscaler/v"
		to   = "prod/Deployment/web"
	)
	ids := resources{present: []string{from, to}, absent: []string{"default/Deployment/web"}}
	// Mermaid names the namespace on a subgraph and not on a node.
	drawn := resources{
		present: []string{"VerticalPodAutoscaler/v", "Deployment/web"},
		absent:  []string{"default/Deployment/web"},
	}
	assertEveryFormat(t, groupsYAML, ids, drawn)

	t.Run("Mermaid link", func(t *testing.T) {
		output := string(analyze(t, groupsYAML, "mermaid", false))

		assert.Contains(t, output, `["namespace prod"]`)
		assert.Contains(t, output, "n1 --> n2\n")
		assert.NotContains(t, output, "missing")
	})

	t.Run("DOT link", func(t *testing.T) {
		assert.Contains(t, string(analyze(t, groupsYAML, "dot", false)), `"`+from+`" -> "`+to+`"`)
	})

	t.Run("JSON link", func(t *testing.T) {
		var doc dependency.JSONGraph
		require.NoError(t, json.Unmarshal(analyze(t, groupsYAML, "json", false), &doc))

		assert.Equal(t, []dependency.JSONEdge{{From: from, To: to, Reason: "targetRef"}}, doc.Edges)
	})

	t.Run("tree", func(t *testing.T) {
		code, stdout, stderr := run(t, groupsYAML, "analyze")

		require.Equal(t, exitOK, code, stderr)
		assert.Contains(t, stdout, "└─ "+to)
		assert.NotContains(t, stdout, "not in input")
	})

	t.Run("why", func(t *testing.T) {
		code, stdout, stderr := run(t, groupsYAML, "why", "Deployment/web")

		require.Equal(t, exitOK, code, stderr)
		assert.Contains(t, stdout, from)
		assert.NotContains(t, stdout, "not in input")
	})
}

// Adding the Deployment under an old group fixes the reference.
func TestAnalyzeCommand_Groups_Diff(t *testing.T) {
	before, after := writeTestInput(t, groupsVPA), writeTestInput(t, groupsYAML)

	tests := []struct{ format, want string }{
		{"text", "* fixed reference " + groupsMissing},
		{"json", `"fixed": [` + "\n    {\n      \"from\": \"default/VerticalPodAutoscaler/v\""},
		{"markdown", "Fixes 1 broken reference"},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			code, stdout, stderr := run(t, "", "diff", before, after, "-o", tt.format)

			require.Equal(t, exitFound, code, stderr)
			assert.Contains(t, stdout, tt.want)
		})
	}

	t.Run("a custom kind fixes nothing", func(t *testing.T) {
		custom := writeTestInput(t, strings.Replace(groupsYAML, "extensions/v1beta1", "example.com/v1", 1))

		_, stdout, stderr := run(t, "", "diff", before, custom)

		assert.NotContains(t, stdout, "fixed reference", stderr)
	})
}

// A target without a group means the one in the namespace of the reference.
func TestAnalyzeCommand_Groups_NoGroup_EveryFormat(t *testing.T) {
	const (
		input = `
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata: {name: h, namespace: prod}
spec: {scaleTargetRef: {kind: StatefulSet, name: web}}
---
apiVersion: apps.kruise.io/v1alpha1
kind: StatefulSet
metadata: {name: web, namespace: prod}
---
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: web}
`
		from  = "prod/HorizontalPodAutoscaler/h"
		to    = "prod/StatefulSet.apps.kruise.io/web"
		other = "default/StatefulSet/web"
	)
	ids := resources{present: []string{from, to}, absent: []string{other}}
	// DOT, Mermaid and SVG may name a node without its group or namespace.
	drawn := resources{present: []string{"HorizontalPodAutoscaler/h"}}
	assertEveryFormat(t, input, ids, drawn)

	t.Run("JSON link", func(t *testing.T) {
		var doc dependency.JSONGraph
		require.NoError(t, json.Unmarshal(analyze(t, input, "json", false), &doc))

		assert.Equal(t, []dependency.JSONEdge{{From: from, To: to, Reason: "scaleTargetRef"}}, doc.Edges)
	})

	t.Run("DOT link", func(t *testing.T) {
		output := string(analyze(t, input, "dot", false))

		assert.Contains(t, output, `"`+from+`" -> "`+to+`"`)
		assert.NotContains(t, output, `-> "`+other+`"`)
	})

	t.Run("tree", func(t *testing.T) {
		code, stdout, stderr := run(t, input, "analyze")

		require.Equal(t, exitOK, code, stderr)
		assert.Contains(t, stdout, "└─ "+to)
		assert.NotContains(t, stdout, "└─ "+other)
	})

	t.Run("why", func(t *testing.T) {
		code, stdout, stderr := run(t, input, "why", to)

		require.Equal(t, exitOK, code, stderr)
		assert.Contains(t, stdout, from)
	})

	t.Run("check", func(t *testing.T) {
		assertCheck(t, input, wantReport{})
	})
}
