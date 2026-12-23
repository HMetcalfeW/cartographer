package cmd

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// podNamesYAML follows the Kafka chart, which gives each broker a Service of its
// own. The last two Services select no pod that there can be.
const podNamesYAML = `
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: kafka, namespace: a}
spec:
  replicas: 2
  selector: {matchLabels: {app.kubernetes.io/name: kafka}}
  template:
    metadata: {labels: {app.kubernetes.io/name: kafka}}
    spec: {containers: [{name: k, image: "k:1", ports: [{name: external, containerPort: 9094}]}]}
---
apiVersion: v1
kind: Service
metadata: {name: kafka-0-external, namespace: a}
spec:
  type: LoadBalancer
  ports: [{port: 9094, targetPort: external}]
  selector: {app.kubernetes.io/name: kafka, statefulset.kubernetes.io/pod-name: kafka-0}
---
apiVersion: v1
kind: Service
metadata: {name: kafka-idx, namespace: a}
spec:
  ports: [{port: 9094}]
  selector: {app.kubernetes.io/name: kafka, apps.kubernetes.io/pod-index: "1"}
---
apiVersion: batch/v1
kind: Job
metadata: {name: mig, namespace: a}
spec: {template: {spec: {restartPolicy: Never, containers: [{name: k, image: "k:1"}]}}}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: mig, namespace: a}
spec: {podSelector: {matchLabels: {batch.kubernetes.io/job-name: mig}}}
---
apiVersion: v1
kind: Service
metadata: {name: kafka-apart, namespace: a}
spec:
  ports: [{port: 9094}]
  selector: {statefulset.kubernetes.io/pod-name: kafka-0, apps.kubernetes.io/pod-index: "1"}
---
apiVersion: v1
kind: Service
metadata: {name: kafka-x, namespace: a}
spec:
  ports: [{port: 9094}]
  selector: {statefulset.kubernetes.io/pod-name: kafka-x}
`

// drawnEdges returns the links that output draws, as the format writes them.
func drawnEdges(t *testing.T, format string, output []byte) []string {
	t.Helper()
	if format == "json" {
		var graph struct {
			Edges []struct{ From, To, Reason string }
		}
		require.NoError(t, json.Unmarshal(output, &graph))
		edges := make([]string, len(graph.Edges))
		for i, e := range graph.Edges {
			edges[i] = fmt.Sprintf("%s %s %s", e.From, e.Reason, e.To)
		}
		return edges
	}
	patterns := map[string]string{
		"dot":     `(?m)^  "[^"]+" -> "[^"]+" \[tooltip="[^"]+"`,
		"mermaid": `(?m)^    n\d+ \S+ n\d+$`,
		"svg":     `<title>[^<]+->[^<]+</title>`,
	}
	text := string(output)
	if format == "svg" {
		text = html.UnescapeString(text)
	}
	edges := regexp.MustCompile(patterns[format]).FindAllString(text, -1)
	for i, e := range edges {
		edges[i] = strings.TrimSpace(e)
	}
	return edges
}

func TestAnalyzeCommand_PodNameLinks(t *testing.T) {
	want := map[string][]string{
		"json": {
			"a/NetworkPolicy/mig podSelector a/Job/mig",
			"a/Service/kafka-0-external selector a/StatefulSet/kafka",
			"a/Service/kafka-idx selector a/StatefulSet/kafka",
		},
		"dot": {
			`"a/NetworkPolicy/mig" -> "a/Job/mig" [tooltip="podSelector"`,
			`"a/Service/kafka-0-external" -> "a/StatefulSet/kafka" [tooltip="selector"`,
			`"a/Service/kafka-idx" -> "a/StatefulSet/kafka" [tooltip="selector"`,
		},
		// The drawn nodes are numbered in the order of their IDs.
		"mermaid": {"n2 -.-> n1", "n3 -.-> n5", "n4 -.-> n5"},
		"svg": {
			"<title>a/NetworkPolicy/mig->a/Job/mig</title>",
			"<title>a/Service/kafka-0-external->a/StatefulSet/kafka</title>",
			"<title>a/Service/kafka-idx->a/StatefulSet/kafka</title>",
		},
	}
	for format, edges := range want {
		t.Run(format, func(t *testing.T) {
			assert.ElementsMatch(t, edges, drawnEdges(t, format, analyze(t, podNamesYAML, format, false)))
		})
	}

	t.Run("png", func(t *testing.T) {
		unlinked := strings.NewReplacer("kafka-0}", "kafka-x}", `pod-index: "1"}`, `pod-index: "x"}`,
			"job-name: mig}", "job-name: other}").Replace(podNamesYAML)

		assert.NotEqual(t, analyze(t, unlinked, "png", false), analyze(t, podNamesYAML, "png", false))
	})

	t.Run("tree", func(t *testing.T) {
		code, stdout, stderr := run(t, podNamesYAML, "analyze", "-")

		require.Equal(t, exitOK, code, stderr)
		assert.Contains(t, stdout, "NetworkPolicy/mig\n└─ Job/mig ")
		assert.Regexp(t, `Service/kafka-0-external\n└─ StatefulSet/kafka +selector`, stdout)
		assert.Regexp(t, `Service/kafka-idx\n└─ StatefulSet/kafka \(\*\) +selector`, stdout)
		assert.NotRegexp(t, `Service/kafka-(apart|x)\n└─`, stdout)
	})
}

// A link by pod name also has the named targetPort compared with the ports of
// the StatefulSet.
func TestCheckCommand_PodNameTargetPort(t *testing.T) {
	code, stdout, stderr := run(t, podNamesYAML, "check", "-")

	assert.Equal(t, exitOK, code, stderr)
	assert.Empty(t, stdout)

	code, stdout, stderr = run(t, strings.Replace(podNamesYAML, "targetPort: external", "targetPort: externl", 1),
		"check", "-")

	assert.Equal(t, exitFound, code, stderr)
	assert.Contains(t, stdout,
		"ERROR a/Service/kafka-0-external -> a/StatefulSet/kafka (selector): port externl not in input\n")
	assert.Contains(t, stdout, "1 broken reference\n")
}
