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
		assertDiffBroken(t, gadget+secrets, gadget, []brokenReference{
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
