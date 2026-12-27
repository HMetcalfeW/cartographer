package cmd

import (
	"fmt"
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
func assertDiffBroken(t *testing.T, before, after string, want []diffReference, args ...string) {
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
		var doc struct{ Broken []diffEntry }
		decode(t, diff(t, formatJSON), &doc)

		var got []diffReference
		for _, e := range doc.Broken {
			got = append(got, diffReference{e.From, e.To, e.Reason})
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

type diffReference struct{ from, to, reason string }

type diffEntry struct{ From, To, Reason string }

var diffSubject = diffReference{"prod/RoleBinding/read", "default/ServiceAccount/x", "subject"}

// A new reference into "default" is broken only if the input holds that
// namespace, which a cluster-scoped object does not show.
func TestDiffCommand_ScopeClusterScopedCustomKind(t *testing.T) {
	namespaced := strings.Replace(scopeSnapshotClass, "kind: VolumeSnapshotClass", "kind: VolumeSnapshot", 1)

	t.Run("a cluster-scoped one", func(t *testing.T) {
		assertDiffBroken(t, scopeSnapshotClass+diffScopeBinding, scopeSnapshotClass+diffScopeSubjects, nil)
	})

	t.Run("a namespaced one", func(t *testing.T) {
		assertDiffBroken(t, namespaced+diffScopeBinding, namespaced+diffScopeSubjects,
			[]diffReference{diffSubject})
	})
}

func TestDiffCommand_ScopeFromOldCRD(t *testing.T) {
	policy := scopeProd[:strings.Index(scopeProd, "---")]
	before := policy + diffScopeBinding

	t.Run("only OLD has the CRD", func(t *testing.T) {
		assertDiffBroken(t, before+scopePolicyCRD, policy+diffScopeSubjects, []diffReference{diffSubject})
	})

	t.Run("only NEW has the CRD", func(t *testing.T) {
		assertDiffBroken(t, before, policy+diffScopeSubjects+scopePolicyCRD, []diffReference{diffSubject})
	})

	t.Run("neither has the CRD", func(t *testing.T) {
		assertDiffBroken(t, before, policy+diffScopeSubjects, nil)
	})

	t.Run("OLD has the CRD of another kind", func(t *testing.T) {
		other := strings.Replace(scopePolicyCRD, "kind: ClusterPolicy}", "kind: Policy}", 1)

		assertDiffBroken(t, before+other, policy+diffScopeSubjects, nil)
	})
}

// assertDiffFixed asserts which references each format of "diff" lists as
// fixed, and that none lists one as broken. Markdown only counts the fixed ones.
func assertDiffFixed(t *testing.T, before, after string, want []diffReference) {
	t.Helper()
	oldFile, newFile := writeTestInput(t, before), writeTestInput(t, after)
	diff := func(t *testing.T, format string) string {
		t.Helper()
		return assertDiff(t, exitFound, "", oldFile, newFile, "-o", format)
	}

	t.Run("text", func(t *testing.T) {
		var lines strings.Builder
		for _, w := range want {
			lines.WriteString("* fixed reference " + w.from + " -> " + w.to + " (" + w.reason + "): not in input\n")
		}
		assert.Equal(t, lines.String(), referenceLines(diff(t, formatText)))
	})

	t.Run("json", func(t *testing.T) {
		var doc struct{ Broken, Fixed []diffEntry }
		decode(t, diff(t, formatJSON), &doc)

		var got []diffReference
		for _, e := range doc.Fixed {
			got = append(got, diffReference{e.From, e.To, e.Reason})
		}
		assert.Equal(t, want, got)
		assert.Empty(t, doc.Broken)
	})

	t.Run("markdown", func(t *testing.T) {
		out := diff(t, formatMarkdown)

		assert.NotContains(t, out, "### Broken by this change")
		if len(want) == 0 {
			assert.NotContains(t, out, "broken reference")
			return
		}
		assert.Contains(t, out, fmt.Sprintf("Fixes %d broken reference\n", len(want)))
	})
}

// OLD skips a reference into "default" as external on its own, and reports it
// with the CRD that only NEW has.
func TestDiffCommand_ScopeFromNewCRD(t *testing.T) {
	const account = "---\napiVersion: v1\nkind: ServiceAccount\nmetadata: {name: x, namespace: default}\n"
	policy := scopeProd[:strings.Index(scopeProd, "---")]
	before := policy + diffScopeSubjects

	t.Run("NEW removes the subject", func(t *testing.T) {
		assertDiffFixed(t, before, policy+diffScopeBinding+scopePolicyCRD, []diffReference{diffSubject})
	})

	t.Run("NEW declares the account", func(t *testing.T) {
		assertDiffFixed(t, before, before+account+scopePolicyCRD, []diffReference{diffSubject})
	})

	t.Run("NEW still lacks the account", func(t *testing.T) {
		assertDiffFixed(t, before, before+scopePolicyCRD, nil)
	})

	t.Run("neither has the CRD", func(t *testing.T) {
		assertDiffFixed(t, before, policy+diffScopeBinding, nil)
	})
}

// A rule of a refs file whose field is called as an opt-in rule of check must
// not have its broken references taken for that rule's warnings.
func TestDiffCommand_ClassOfRefsRules(t *testing.T) {
	const (
		gadget = "apiVersion: example.com/v1\nkind: Gadget\nmetadata: {name: g, namespace: shop}\n" +
			"spec: {unpinnedImage: a, emptySelector: {name: b}, secretName: c}\n"
		secrets = "---\napiVersion: v1\nkind: Secret\nmetadata: {name: a, namespace: shop}\n" +
			"---\napiVersion: v1\nkind: Secret\nmetadata: {name: b, namespace: shop}\n" +
			"---\napiVersion: v1\nkind: Secret\nmetadata: {name: c, namespace: shop}\n"
		refs = "nameReference: [{kind: Secret, fieldSpecs: [{kind: Gadget, path: spec/unpinnedImage}, " +
			"{kind: Gadget, path: spec/emptySelector/name}, {kind: Gadget, path: spec/secretName}]}]"
		from = "shop/Gadget.example.com/g"
	)
	file := writeRefs(t, refs)

	t.Run("broken", func(t *testing.T) {
		assertDiffBroken(t, gadget+secrets, gadget, []diffReference{
			{from, "shop/Secret/a", "refs:unpinnedImage"},
			{from, "shop/Secret/b", "refs:emptySelector"},
			{from, "shop/Secret/c", "secretName"},
		}, "--refs", file)
	})

	t.Run("fixed", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", writeTestInput(t, gadget), writeTestInput(t, gadget+secrets),
			"--refs", file)

		assert.Equal(t, "* fixed reference "+from+" -> shop/Secret/a (refs:unpinnedImage): not in input\n"+
			"* fixed reference "+from+" -> shop/Secret/b (refs:emptySelector): not in input\n"+
			"* fixed reference "+from+" -> shop/Secret/c (secretName): not in input\n", referenceLines(out))
	})

	t.Run("broken on both sides", func(t *testing.T) {
		before := writeTestInput(t, gadget)
		after := writeTestInput(t, gadget+"---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: o, namespace: shop}\n")

		out := assertDiff(t, exitFound, "", before, after, "--refs", file)

		assert.Empty(t, referenceLines(out))
	})
}
