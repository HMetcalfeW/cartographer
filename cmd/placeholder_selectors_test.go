package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// placeholderSelector is a Service whose selector value is filled in later, as
// Flux fills it, and the Deployment with the same text.
const placeholderSelector = `apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: "${APP}"}, ports: [{port: 80, targetPort: http}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    metadata: {labels: {app: "${APP}"}}
    spec: {containers: [{name: c, image: a:1, ports: [{name: http, containerPort: 80}]}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: other, namespace: shop}
spec:
  template:
    metadata: {labels: {app: other}}
    spec: {containers: [{name: c, image: a:1}]}
`

func TestAnalyzeCommand_PlaceholderSelector(t *testing.T) {
	linked := map[string]string{
		"dot":     `"shop/Service/web" -> "shop/Deployment/api"`,
		"mermaid": "-.->",
		"json":    `"from": "shop/Service/web"`,
		"svg":     "<title>shop/Service/web&#45;&gt;shop/Deployment/api</title>",
	}
	for _, format := range allFormats {
		t.Run(format, func(t *testing.T) {
			output := analyze(t, placeholderSelector, format, false)

			if format == "png" {
				return
			}
			assert.Contains(t, string(output), linked[format])
			// One link: nothing reaches the other Deployment.
			links := map[string]string{"dot": " -> ", "mermaid": "-.->", "json": `"from":`, "svg": `class="edge"`}
			assert.Equal(t, 1, strings.Count(string(output), links[format]))
		})
	}

	t.Run("why", func(t *testing.T) {
		code, stdout, stderr := run(t, placeholderSelector, "why", "shop/Deployment/api")

		require.Equal(t, exitOK, code, stderr)
		assert.Empty(t, stderr)
		assert.Contains(t, stdout, "Service/web  selector")
	})
}

func TestCheckCommand_PlaceholderSelector(t *testing.T) {
	const (
		filled = `apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: "${APP}"}}
---
apiVersion: v1
kind: Service
metadata: {name: typo, namespace: shop}
spec: {selector: {app: typo}}
---
apiVersion: v1
kind: Pod
metadata: {name: p, namespace: shop, labels: {app: web}}
spec: {containers: [{name: c}]}
`
		skipped = "shop/Service/web -> app=${APP} (emptySelector)"
		found   = "shop/Service/typo -> app=typo (emptySelector)"
	)
	for _, format := range []string{formatText, formatGitHub, formatJSON} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, filled, "check", "--selectors", "-o", format)

			assert.Equal(t, exitFound, code, stderr)
			assert.Empty(t, stderr)
			if format == formatJSON {
				assertJSONReport(t, []byte(stdout),
					wantReport{found: []string{found}, skipped: []string{skipped + " placeholder"}})
				return
			}
			assert.Contains(t, stdout, "1 skipped (1 placeholder)")
			assert.Contains(t, stdout, "app=typo")
			assert.NotContains(t, stdout, "${APP} (")
		})
	}
}

func TestDiffCommand_PlaceholderSelectorTargetPort(t *testing.T) {
	const (
		service = `apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: "${APP}"}, ports: [{port: 80, targetPort: http}]}
---
apiVersion: v1
kind: Pod
metadata: {name: p, namespace: shop, labels: {app: "${APP}"}}
`
		named   = service + "spec: {containers: [{name: c, ports: [{name: http, containerPort: 80}]}]}\n"
		renamed = service + "spec: {containers: [{name: c, ports: [{name: web, containerPort: 80}]}]}\n"
		line    = "shop/Service/web -> shop/Pod/p (selector): port http not in input"
	)

	code, stdout, stderr := run(t, renamed, "diff", writeTestInput(t, named), "-")
	assert.Equal(t, exitFound, code, stderr)
	assert.Contains(t, stdout, "! broken reference "+line)

	code, stdout, stderr = run(t, named, "diff", writeTestInput(t, named), "-")
	assert.Equal(t, exitOK, code, stderr)
	assert.NotContains(t, stdout, line)
}
