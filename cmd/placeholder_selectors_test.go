package cmd

import (
	"net/http"
	"os"
	"path/filepath"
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

// runtimeMonitors select by labels that are set on running pods, and name a port
// that no container has.
const runtimeMonitors = `apiVersion: apps/v1
kind: StatefulSet
metadata: {name: web, namespace: shop}
spec:
  template:
    metadata: {labels: {app: web}}
    spec: {containers: [{name: c, image: a:1, ports: [{name: http, containerPort: 80}]}]}
---
apiVersion: batch/v1
kind: Job
metadata: {name: migrate, namespace: shop}
spec:
  template:
    metadata: {labels: {app: migrate}}
    spec: {containers: [{name: c, image: a:1, ports: [{name: http, containerPort: 80}]}]}
---
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: index, namespace: shop}
spec: {selector: {matchLabels: {apps.kubernetes.io/pod-index: "0"}}, podMetricsEndpoints: [{port: metrics}]}
---
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: named, namespace: shop}
spec: {selector: {matchLabels: {statefulset.kubernetes.io/pod-name: web-0}}, podMetricsEndpoints: [{port: metrics}]}
---
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: job, namespace: shop}
spec: {selector: {matchLabels: {job-name: migrate}}, podMetricsEndpoints: [{port: metrics}]}
---
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: unsure, namespace: shop}
spec:
  selector:
    matchLabels: {app: web}
    matchExpressions: [{key: statefulset.kubernetes.io/pod-name, operator: NotIn, values: ["${X}"]}]
  podMetricsEndpoints: [{port: metrics}]
`

func TestCheckCommand_MonitorRuntimeLabels(t *testing.T) {
	code, stdout, stderr := run(t, runtimeMonitors, "check", "-")

	require.Equal(t, exitFound, code, stderr)
	assert.Empty(t, stderr)
	for _, line := range []string{
		"shop/PodMonitor.monitoring.coreos.com/index -> shop/StatefulSet/web",
		"shop/PodMonitor.monitoring.coreos.com/named -> shop/StatefulSet/web",
		"shop/PodMonitor.monitoring.coreos.com/job -> shop/Job/migrate",
	} {
		assert.Contains(t, stdout, line+" (selector): port metrics not in input")
	}
	assert.NotContains(t, stdout, "shop/PodMonitor.monitoring.coreos.com/unsure -> ")
	assert.Contains(t, stdout, "1 skipped (1 placeholder)")
}

// clusterOf makes a cluster with the StatefulSet shop/web, whose pods have the
// label app=web, and the PodMonitor shop/m with the selector.
func clusterOf(t *testing.T, selector string) {
	t.Helper()
	isolate(t)
	serveCustom(t, map[string]string{
		"statefulsets": `{"apiVersion":"apps/v1","kind":"StatefulSet","metadata":{"name":"web","namespace":"shop"},` +
			`"spec":{"template":{"metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"c",` +
			`"ports":[{"name":"http","containerPort":80}]}]}}}}`,
		"podmonitors": `{"apiVersion":"monitoring.coreos.com/v1","kind":"PodMonitor",` +
			`"metadata":{"name":"m","namespace":"shop"},` +
			`"spec":{"selector":` + selector + `,"podMetricsEndpoints":[{"port":"metrics"}]}}`,
		"services": `{"apiVersion":"v1","kind":"Service","metadata":{"name":"api","namespace":"shop"},` +
			`"spec":{"selector":{"app":"${X}"}}}`,
	}, map[string]http.HandlerFunc{
		"/apis": answer(http.StatusOK, `{"kind":"APIGroupDiscoveryList","items":[`+
			discoveryGroupOf("monitoring.coreos.com", "podmonitors", "PodMonitor", "Namespaced")+`]}`),
	})
}

// clusterArgs are the flags that read the cluster of clusterOf, whose monitors
// only the rules of a refs file ask for.
func clusterArgs(t *testing.T) []string {
	t.Helper()
	refs := writeRefs(t, "nameReference:\n- {kind: ConfigMap, fieldSpecs: "+
		"[{kind: PodMonitor, group: monitoring.coreos.com, path: spec/x}]}\n")
	return []string{"--cluster", "-A", "--refs", refs}
}

func TestCheckCommand_Cluster_MonitorRuntimeLabels(t *testing.T) {
	clusterOf(t, `{"matchLabels":{"apps.kubernetes.io/pod-index":"0"}}`)

	code, stdout, stderr := call("", append([]string{"check"}, clusterArgs(t)...)...)

	require.Equal(t, exitFound, code, stderr)
	assert.Contains(t, stdout,
		"shop/PodMonitor.monitoring.coreos.com/m -> shop/StatefulSet/web (selector): port metrics not in input")
}

// A cluster holds every value as it is, so one with "${...}" is as invalid as
// any other.
func TestCheckCommand_Cluster_LiteralSelectors(t *testing.T) {
	for name, selector := range map[string]string{
		"matchLabels": `{"matchLabels":{"app":"${X}"}}`,
		"NotIn":       `{"matchExpressions":[{"key":"app","operator":"NotIn","values":["${X}"]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			clusterOf(t, selector)

			code, stdout, stderr := call("", append([]string{"check", "--selectors"}, clusterArgs(t)...)...)

			assert.Equal(t, exitOK, code, stdout)
			assert.NotContains(t, stdout, "shop/StatefulSet/web")
			assert.NotContains(t, stdout, "shop/Service/api")
			for _, id := range []string{"shop/PodMonitor.monitoring.coreos.com/m", "shop/Service/api"} {
				assert.Regexp(t, `Ignoring invalid selector.*id=`+id, stderr)
			}
		})
	}
}

func TestAnalyzeCommand_Cluster_LiteralSelectors(t *testing.T) {
	linked := map[string]string{
		"dot":     `-> "shop/StatefulSet/web"`,
		"mermaid": "-.->",
		"json":    `"to": "shop/StatefulSet/web"`,
		"svg":     "&#45;&gt;shop/StatefulSet/web</title>",
	}
	for _, format := range allFormats {
		for name, tt := range map[string]struct {
			selector string
			drawn    bool
		}{
			"filled": {`{"matchExpressions":[{"key":"app","operator":"NotIn","values":["${X}"]}]}`, false},
			"plain":  {`{"matchLabels":{"app":"web"}}`, true},
		} {
			t.Run(format+" "+name, func(t *testing.T) {
				clusterOf(t, tt.selector)
				args := clusterArgs(t)
				file := filepath.Join(t.TempDir(), "graph."+format)

				code, _, stderr := call("", append([]string{"analyze", "-o", format, "--out", file}, args...)...)

				require.Equal(t, exitOK, code, stderr)
				assert.Equal(t, !tt.drawn, strings.Contains(stderr,
					`msg="Ignoring invalid selector" id=shop/PodMonitor.monitoring.coreos.com/m`), stderr)
				output, err := os.ReadFile(file)
				require.NoError(t, err)
				if format == "png" {
					return
				}
				assert.Equal(t, tt.drawn, strings.Contains(string(output), linked[format]), string(output))
			})
		}
	}
}

// sameTextSelector is a Service that selects by a value filled in later, the
// Deployment with that text, and one whose label has more beside it.
func sameTextSelector(port, other string) string {
	return `apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: "${APP}"}, ports: [{port: 80, targetPort: http}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec:
  template:
    metadata: {labels: {app: "${APP}"}}
    spec: {containers: [{name: c, image: "x:1", ports: [{name: ` + port + `, containerPort: 80}]}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: worker, namespace: shop}
spec:
  template:
    metadata: {labels: {app: "` + other + `"}}
    spec: {containers: [{name: c, image: "x:1", ports: [{name: http, containerPort: 80}]}]}
`
}

func TestCheckCommand_PlaceholderSameText(t *testing.T) {
	const found = "shop/Service/web -> shop/Deployment/web (selector)"
	for _, format := range []string{formatText, formatGitHub, formatJSON} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, sameTextSelector("web", "${APP}-worker"), "check", "-o", format)

			assert.Equal(t, exitFound, code, stderr)
			assert.Empty(t, stderr)
			assert.NotContains(t, stdout, "placeholder")
			if format == formatJSON {
				assert.Contains(t, stdout, `"port": "http"`)
				return
			}
			assert.Contains(t, stdout, found)
		})

		t.Run(format+" a plain label may be it", func(t *testing.T) {
			code, stdout, stderr := run(t, sameTextSelector("web", "other"), "check", "-o", format)

			assert.Equal(t, exitOK, code, stderr)
			assert.NotContains(t, stdout, found)
		})
	}

	t.Run("selectors", func(t *testing.T) {
		const manifest = `apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: "${APP}"}}
---
apiVersion: v1
kind: Pod
metadata: {name: p, namespace: shop, labels: {app: "${APP}-web"}}
spec: {containers: [{name: c}]}
`
		code, stdout, stderr := run(t, manifest, "check", "--selectors")

		assert.Equal(t, exitFound, code, stderr)
		assert.Contains(t, stdout, "app=${APP}")
		assert.NotContains(t, stdout, "placeholder")
	})
}

// A port that only a pod of another value has was not there to fix.
func TestDiffCommand_PlaceholderSameText(t *testing.T) {
	fixed := map[string]string{
		formatText:     "shop/Service/web -> shop/Deployment/web (selector): port http not in input",
		formatJSON:     `"port": "http"`,
		formatMarkdown: "Fixes 1 broken reference",
	}
	for _, format := range diffFormats {
		t.Run(format, func(t *testing.T) {
			before := writeTestInput(t, sameTextSelector("web", "${APP}-worker"))
			after := writeTestInput(t, sameTextSelector("http", "${APP}-worker"))

			code, stdout, stderr := run(t, "", "diff", before, after, "-o", format)

			assert.Equal(t, exitFound, code, stderr)
			assert.Contains(t, stdout, fixed[format])
		})
	}
}

// longPodName is a StatefulSet whose name has no room for a stand-in beside an
// ordinal, and the Service that selects its first pod.
func longPodName(selected string) string {
	name := strings.Repeat("n", 52) + "${X}"
	return `apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {statefulset.kubernetes.io/pod-name: "` + selected + name + `-0"}, ports: [{port: 80, targetPort: http}]}
---
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: "` + name + `", namespace: shop}
spec:
  template:
    metadata: {labels: {app: web}}
    spec: {containers: [{name: c, image: "a:1", ports: [{name: web, containerPort: 80}]}]}
`
}

func TestAnalyzeCommand_PlaceholderLongPodName(t *testing.T) {
	links := map[string]string{"dot": " -> ", "mermaid": "-.->", "json": `"from":`, "svg": `class="edge"`}
	for _, format := range allFormats {
		for name, tt := range map[string]struct {
			selected string
			links    int
		}{"its pod": {"", 1}, "another pod": {"m", 0}} {
			t.Run(format+" "+name, func(t *testing.T) {
				output := analyze(t, longPodName(tt.selected), format, false)

				if format == "png" {
					return
				}
				assert.Equal(t, tt.links, strings.Count(string(output), links[format]), string(output))
			})
		}
	}
}

func TestCheckCommand_PlaceholderLongPodName(t *testing.T) {
	code, stdout, stderr := run(t, longPodName(""), "check")

	assert.Equal(t, exitFound, code, stderr)
	assert.Contains(t, stdout, "port http not in input")
}

// -n says where an object without a namespace is, so a selector with a "${...}"
// cannot turn out to choose a pod of another one.
func TestCheckCommand_PlaceholderSelectorNamespaceGiven(t *testing.T) {
	const (
		manifests = `apiVersion: v1
kind: Service
metadata: {name: web}
spec: {selector: {app: "${APP}"}}
---
apiVersion: v1
kind: Pod
metadata: {name: bystander, labels: {tier: db}}
spec: {containers: [{name: c}]}
---
apiVersion: v1
kind: Pod
metadata: {name: p, namespace: shop, labels: {app: web}}
spec: {containers: [{name: c}]}
`
		found = "/Service/web -> app=${APP} (emptySelector)"
	)

	code, stdout, stderr := run(t, manifests, "check", "--selectors", "-o", formatJSON)
	assert.Equal(t, exitOK, code, stderr)
	assertJSONReport(t, []byte(stdout), wantReport{skipped: []string{"default" + found + " placeholder"}})

	code, stdout, stderr = run(t, manifests, "check", "--selectors", "-n", "prod", "-o", formatJSON)
	assert.Equal(t, exitFound, code, stderr)
	assertJSONReport(t, []byte(stdout), wantReport{found: []string{"prod" + found}})
}
