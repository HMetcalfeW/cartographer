package check_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	objs, err := parser.ParseYAML([]byte(widget))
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
		assert.Contains(t, text, "("+dependency.PrintableText(reason)+"): not in input\n")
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
