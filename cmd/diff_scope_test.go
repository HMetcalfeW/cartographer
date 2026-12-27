package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// diffScopeSubjects are the objects of scopeProd without its custom one, and
// diffScopeBinding is them before the binding had a subject.
var (
	diffScopeSubjects = scopeProd[strings.Index(scopeProd, "---"):]
	diffScopeBinding  = diffScopeSubjects[:strings.Index(diffScopeSubjects, "subjects:")]
)

// assertDiffBroken asserts which references each format of "diff" lists as
// broken, where want holds each as its finding and line in NEW.
func assertDiffBroken(t *testing.T, before, after string, want []brokenReference, args ...string) {
	t.Helper()
	oldFile, newFile := writeTestInput(t, before), writeTestInput(t, after)
	diff := func(t *testing.T, format string) string {
		t.Helper()
		return assertDiff(t, exitFound, "", append([]string{oldFile, newFile, "-o", format}, args...)...)
	}

	t.Run("text", func(t *testing.T) {
		var lines strings.Builder
		for _, w := range want {
			lines.WriteString("! broken reference " + w.from + " -> " + w.to + " (" + w.reason + "): not in input\n")
		}
		assert.Equal(t, lines.String(), referenceLines(diff(t, formatText)))
	})

	t.Run("json", func(t *testing.T) {
		var doc struct{ Broken []brokenEntry }
		decode(t, diff(t, formatJSON), &doc)

		var got []brokenReference
		for _, e := range doc.Broken {
			got = append(got, brokenReference{e.From, e.To, e.Reason})
		}
		assert.Equal(t, want, got)
	})

	t.Run("markdown", func(t *testing.T) {
		out := diff(t, formatMarkdown)

		assert.Equal(t, len(want), strings.Count(out, "| `not in input` |"), out)
		assert.Equal(t, len(want) > 0, strings.Contains(out, "### Broken by this change"), out)
		for _, w := range want {
			assert.Contains(t, out, "| `"+w.from+" -> "+w.to+" ("+w.reason+")` | `not in input` |\n")
		}
	})
}

type brokenReference struct{ from, to, reason string }

type brokenEntry struct{ From, To, Reason string }

var brokenSubject = brokenReference{"prod/RoleBinding/read", "default/ServiceAccount/x", "subject"}

// A new reference into "default" is broken only if the input holds that
// namespace, which a cluster-scoped object does not show.
func TestDiffCommand_ScopeClusterScopedCustomKind(t *testing.T) {
	namespaced := strings.Replace(scopeSnapshotClass, "kind: VolumeSnapshotClass", "kind: VolumeSnapshot", 1)

	t.Run("a cluster-scoped one", func(t *testing.T) {
		assertDiffBroken(t, scopeSnapshotClass+diffScopeBinding, scopeSnapshotClass+diffScopeSubjects, nil)
	})

	t.Run("a namespaced one", func(t *testing.T) {
		assertDiffBroken(t, namespaced+diffScopeBinding, namespaced+diffScopeSubjects,
			[]brokenReference{brokenSubject})
	})
}

func TestDiffCommand_ScopeFromOldCRD(t *testing.T) {
	policy := scopeProd[:strings.Index(scopeProd, "---")]
	before := policy + diffScopeBinding

	t.Run("only OLD has the CRD", func(t *testing.T) {
		assertDiffBroken(t, before+scopePolicyCRD, policy+diffScopeSubjects, []brokenReference{brokenSubject})
	})

	t.Run("only NEW has the CRD", func(t *testing.T) {
		assertDiffBroken(t, before, policy+diffScopeSubjects+scopePolicyCRD, []brokenReference{brokenSubject})
	})

	t.Run("neither has the CRD", func(t *testing.T) {
		assertDiffBroken(t, before, policy+diffScopeSubjects, nil)
	})

	t.Run("OLD has the CRD of another kind", func(t *testing.T) {
		other := strings.Replace(scopePolicyCRD, "kind: ClusterPolicy}", "kind: Policy}", 1)

		assertDiffBroken(t, before+other, policy+diffScopeSubjects, nil)
	})
}
