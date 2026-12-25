package check_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/internal/printable"
	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

// The reason of a --refs rule is a part of a path in a file, so no report may
// let it break a line or reach a terminal as it is.
func TestRun_ReasonFromARefsFile(t *testing.T) {
	const (
		reason = "a\"|<b>\\\nERROR\x1b\u009b\u202e"
		// The same characters, escaped as YAML reads them in double quotes.
		written = `a\"|<b>\\\nERROR\x1b\u009b\u202e`
		widget  = "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w}\n" +
			`spec: {"` + written + `": missing}` + "\n" +
			"---\napiVersion: v1\nkind: Secret\nmetadata: {name: s}\n"
		refs = `nameReference: [{kind: Secret, fieldSpecs: [{kind: Widget, path: "spec/` + written + `"}]}]`
	)
	rules, err := dependency.LoadRules(strings.NewReader(refs))
	require.NoError(t, err)
	objs, _, err := parser.ParseYAML([]byte(widget))
	require.NoError(t, err)

	report := check.Run(dependency.Build(objs, dependency.Options{Rules: rules}), check.Options{})

	require.Len(t, report.Findings, 1)
	require.Equal(t, reason, report.Findings[0].Reason)
	assertPrintable := func(t *testing.T, output string) {
		t.Helper()
		for _, raw := range []string{"\x1b", "\u009b", "\u202e"} {
			assert.NotContains(t, output, raw)
		}
	}

	t.Run("text", func(t *testing.T) {
		text := report.Text()

		assertPrintable(t, text)
		assert.Contains(t, text, "("+printable.Text(reason)+"): not in input\n")
		assert.Equal(t, 2, strings.Count(text, "\n"), text)
	})

	t.Run("JSON", func(t *testing.T) {
		output := report.JSON()

		assertPrintable(t, output)
		var doc struct{ Findings []check.Finding }
		require.NoError(t, json.Unmarshal([]byte(output), &doc))
		require.Len(t, doc.Findings, 1)
		assert.Equal(t, reason, doc.Findings[0].Reason)
	})
}

// A reference of a --refs rule that says it is optional is not broken.
// The pods are not at spec.template, where the built-in rules would read them.
func TestRun_OptionalReferenceFromARefsFile(t *testing.T) {
	const refs = `
nameReference:
  - kind: Secret
    fieldSpecs:
      - {kind: Rollout, path: 'spec/workload/spec/containers[]/envFrom[]/secretRef/name'}
      - {kind: Rollout, path: 'spec/workload/spec/volumes[]/secret/secretName'}
`
	const rollout = `
apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: checkout}
spec:
  workload:
    spec:
      containers: [{name: app, envFrom: [{secretRef: {name: env, optional: OPTIONAL}}]}]
      volumes: [{name: v, secret: {secretName: certs, optional: OPTIONAL}}]
---
apiVersion: v1
kind: Secret
metadata: {name: other}
`
	rules, err := dependency.LoadRules(strings.NewReader(refs))
	require.NoError(t, err)
	run := func(t *testing.T, optional string) check.Report {
		t.Helper()
		objs, _, err := parser.ParseYAML([]byte(strings.ReplaceAll(rollout, "OPTIONAL", optional)))
		require.NoError(t, err)
		return check.Run(dependency.Build(objs, dependency.Options{Rules: rules}), check.Options{})
	}

	t.Run("optional is skipped", func(t *testing.T) {
		report := run(t, "true")

		assert.Empty(t, report.Findings)
		require.Len(t, report.Skipped, 2)
		for _, skip := range report.Skipped {
			assert.Equal(t, "optional", skip.Why, skip.To)
		}
	})

	t.Run("required is reported", func(t *testing.T) {
		report := run(t, "false")

		assert.Len(t, report.Findings, 2)
		assert.Empty(t, report.Skipped)
	})
}
