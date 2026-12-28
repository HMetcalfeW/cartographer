package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDiffCommand_Broken_CopiedReferences(t *testing.T) {
	noRef := strings.NewReplacer(", envFrom: [{configMapRef: {name: gone}}]", "")
	const (
		broken = "! broken reference " + copiedConfig + ": not in input\n"
		fixed  = "* fixed reference " + copiedConfig + ": not in input\n"
	)
	both := copiesConfig + copiesRevision
	declared := both + configMapNamed("gone")

	for _, tt := range []struct {
		name          string
		before, after string
		want          string
	}{
		{"the ConfigMap goes", declared, both, broken},
		{"the ConfigMap comes", both, declared, fixed},
		{"a new ReplicationController", copiesConfig, both, ""},
		{"the DeploymentConfig gains the reference", noRef.Replace(copiesConfig) + copiesRevision, both, broken},
		{"the DeploymentConfig drops the reference", both, noRef.Replace(copiesConfig) + copiesRevision, fixed},
		{"only the ReplicationController gains it", noRef.Replace(both), noRef.Replace(copiesConfig) + copiesRevision,
			"! broken reference " + copiedRevision + ": not in input\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, after := writeTestInput(t, tt.before), writeTestInput(t, tt.after)

			out := assertDiff(t, exitFound, "", before, after)
			assert.Equal(t, tt.want, referenceLines(out))

			var doc struct{ Broken, Fixed []struct{ From string } }
			decode(t, assertDiff(t, exitFound, "", before, after, "-o", "json"), &doc)
			assert.Len(t, append(doc.Broken, doc.Fixed...), strings.Count(tt.want, "\n"))

			markdown := assertDiff(t, exitFound, "", before, after, "-o", "markdown")
			assert.Equal(t, strings.HasPrefix(tt.want, "!"), strings.Contains(markdown, "### Broken by this change"))
			assert.Equal(t, strings.HasPrefix(tt.want, "*"), strings.Contains(markdown, "Fixes 1 broken reference"))
		})
	}
}
