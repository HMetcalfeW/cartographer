package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// nearYAML is Deployment/api with what is one link from it.
	nearYAML = `
apiVersion: v1
kind: ConfigMap
metadata: {name: api-config}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  template:
    metadata: {labels: {app: api}}
    spec: {containers: [{name: c, envFrom: [{configMapRef: {name: api-config}}]}]}
---
apiVersion: v1
kind: Service
metadata: {name: api}
spec: {selector: {app: api}}
`

	// lonelyYAML has no link. Its name is not "standalone", which every SVG
	// says of itself.
	lonelyYAML = `
apiVersion: v1
kind: ConfigMap
metadata: {name: lonely}
`

	// farYAML adds an Ingress two links from the Deployment, a sibling that
	// shares its ConfigMap, and a resource without links.
	farYAML = nearYAML + `---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: front}
spec: {defaultBackend: {service: {name: api, port: {number: 80}}}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: worker}
spec:
  template:
    spec:
      containers: [{name: c, envFrom: [{configMapRef: {name: api-config}}, {secretRef: {name: absent-token}}]}]
---` + lonelyYAML
)

// drawnAs analyzes yaml in any of drawnFormats and returns a successful graph.
func drawnAs(t *testing.T, yaml, format string, args ...string) []byte {
	t.Helper()
	if format != graphTree {
		return analyze(t, yaml, format, false, args...)
	}
	code, stdout, stderr := run(t, yaml, append([]string{"analyze", "-"}, args...)...)
	require.Equal(t, 0, code, stderr)
	assert.Empty(t, stderr)
	assert.True(t, strings.HasPrefix(stdout, "stdin "), stdout)
	return []byte(stdout)
}

// assertDrawn checks the resources of a focused graph in every format. A PNG
// has no text to read, so it is compared with the one of an input that holds
// only what the focus should leave.
func assertDrawn(t *testing.T, want resources, same string, args ...string) {
	t.Helper()
	for _, format := range drawnFormats {
		t.Run(format, func(t *testing.T) {
			output := drawnAs(t, farYAML, format, args...)
			if format != graphPNG {
				assertNamed(t, output, want)
				return
			}
			if same != "" {
				assert.Equal(t, drawnAs(t, same, format), output)
			}
			assert.NotEqual(t, drawnAs(t, farYAML, format), output)
		})
	}
}

// The default depth is one link, in each direction on its own.
func TestAnalyzeCommand_Focus(t *testing.T) {
	want := resources{
		present: []string{"Deployment/api", "Service/api", "ConfigMap/api-config"},
		absent:  []string{"Ingress/front", "worker", "absent-token", "lonely"},
	}

	assertDrawn(t, want, nearYAML, "--focus", "Deployment/api")

	t.Run("one is the default", func(t *testing.T) {
		assert.Equal(t,
			drawnAs(t, farYAML, graphTree, "--focus", "Deployment/api"),
			drawnAs(t, farYAML, graphTree, "--focus", "Deployment/api", "--depth", "1"))
	})
}

func TestAnalyzeCommand_FocusDepthZero(t *testing.T) {
	want := resources{
		present: []string{"Deployment/api"},
		absent:  []string{"Service/api", "api-config", "Ingress/front", "worker", "lonely"},
	}

	assertDrawn(t, want, "", "--focus", "Deployment/api", "--depth", "0")
}

func TestAnalyzeCommand_FocusDepthTwo(t *testing.T) {
	want := resources{
		present: []string{"Deployment/api", "Service/api", "ConfigMap/api-config", "Ingress/front"},
		absent:  []string{"worker", "absent-token", "lonely"},
	}

	assertDrawn(t, want, "", "--focus", "Deployment/api", "--depth", "2")
}

// A resource without links is still shown, and nothing is said about it.
func TestAnalyzeCommand_FocusUnlinked(t *testing.T) {
	want := resources{
		present: []string{"ConfigMap/lonely"},
		absent:  []string{"Deployment", "Service", "api-config"},
	}

	assertDrawn(t, want, "", "--focus", "lonely")
}

// A resource that the input lacks is drawn, so it can be focused on.
func TestAnalyzeCommand_FocusNotInInput(t *testing.T) {
	want := resources{
		present: []string{"Secret/absent-token", "Deployment/worker"},
		absent:  []string{"Deployment/api", "api-config", "Ingress/front", "lonely"},
	}

	assertDrawn(t, want, "", "--focus", "Secret/absent-token")
}

func TestAnalyzeCommand_FocusPatterns(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		present []string
		absent  []string
	}{
		{
			name:    "a name matches every kind",
			args:    []string{"--focus", "api", "--depth", "0"},
			present: []string{"default/Deployment/api", "default/Service/api"},
			absent:  []string{"api-config", "Ingress/front", "worker"},
		},
		{
			name:    "a kind in any case",
			args:    []string{"--focus", "deployment/*", "--depth", "0"},
			present: []string{"default/Deployment/api", "default/Deployment/worker"},
			absent:  []string{"Service/api", "api-config"},
		},
		{
			name:    "with a namespace",
			args:    []string{"--focus", "default/Ingress/front", "--depth", "0"},
			present: []string{"default/Ingress/front"},
			absent:  []string{"Service/api", "Deployment"},
		},
		{
			name:    "what is excluded is not a neighbour",
			args:    []string{"--focus", "Deployment/api", "--depth", "3", "--exclude", "Service"},
			present: []string{"default/Deployment/api", "default/ConfigMap/api-config"},
			absent:  []string{"Service/api", "Ingress/front"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := drawnAs(t, farYAML, graphJSON, tt.args...)

			assertNamed(t, output, resources{present: tt.present, absent: tt.absent})
		})
	}
}

func TestAnalyzeCommand_FocusNoMatch(t *testing.T) {
	const noMatch = ": no resource matches"
	const hint = "; for the kind, write --focus "
	const excluded = noMatch + "; what it matches is excluded by --exclude, the config or the default " +
		"(--exclude '' excludes nothing)"

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown name", args: []string{"--focus", "nope"}, want: "nope" + noMatch},
		{name: "name in another case", args: []string{"--focus", "API"}, want: "API" + noMatch},
		{name: "unknown in a kind", args: []string{"--focus", "Deployment/nope"}, want: "Deployment/nope" + noMatch},
		{name: "another namespace", args: []string{"--focus", "prod/Deployment/api"}, want: "prod/Deployment/api" + noMatch},
		{name: "a kind alone", args: []string{"--focus", "Deployment"}, want: "Deployment" + noMatch + hint + "'Deployment/*'"},
		{name: "a kind alone in lower case", args: []string{"--focus", "ingress"}, want: "ingress" + noMatch + hint + "'ingress/*'"},
		{name: "a kind that is absent", args: []string{"--focus", "StatefulSet"}, want: "StatefulSet" + noMatch},
		{name: "excluded by name", args: []string{"--focus", "Deployment/api", "--exclude", "Deployment/api"}, want: "Deployment/api" + excluded},
		{name: "excluded by kind", args: []string{"--focus", "Deployment/*", "--exclude", "Deployment"}, want: "Deployment/*" + excluded},
		{name: "an excluded kind alone", args: []string{"--focus", "Deployment", "--exclude", "Deployment"}, want: "Deployment" + noMatch},
		{name: "a kind in a namespace", args: []string{"--focus", "default/deployment"}, want: "default/deployment" + noMatch + hint + "'default/deployment/*'"},
		{name: "a kind in another namespace", args: []string{"--focus", "prod/Deployment"}, want: "prod/Deployment" + noMatch},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, farYAML, append([]string{"analyze"}, tt.args...)...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: --focus "+tt.want+"\n", stderr)
		})
	}

	t.Run("an older file is kept", func(t *testing.T) {
		output := tempOutputPath(t, "focus-*.dot")
		writeFile(t, output, "keep me")

		code, _, _ := run(t, farYAML, "analyze", "--focus", "nope", "--out", output)

		assert.Equal(t, 2, code)
		assertContent(t, output, "keep me")
	})
}
