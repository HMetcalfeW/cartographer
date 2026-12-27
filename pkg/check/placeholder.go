package check

import (
	"cmp"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// partValue is the name of the key, port or listener that f is about, or "".
func (f Finding) partValue() string { return cmp.Or(f.Key, f.Port, f.Section) }

// noteLater records that f asks for name, when that is filled in later. A name
// that is asked for counts as written too: the string that holds it may read
// otherwise, as a subPath does before it is cleaned.
func (c *checker) noteLater(report *Report, f Finding, name string) {
	if c.filledLater(name) {
		report.laterAsked[f] = name
		report.laterWritten[name] = true
	}
}

// writtenLater returns each name of a node of g, and each string and map key of
// its objects, that is filled in later. noteLater adds those that are asked for.
func (c *checker) writtenLater(g *dependency.Graph) map[string]bool {
	written := make(map[string]bool)
	note := func(s string) {
		if c.filledLater(s) {
			written[s] = true
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			note(v)
		case map[string]any:
			for key, value := range v {
				note(key)
				walk(value)
			}
		case []any:
			for _, value := range v {
				walk(value)
			}
		}
	}
	for _, n := range g.Nodes {
		note(n.Name)
		for _, obj := range g.Objects(n.Ref) {
			walk(obj.Object)
		}
	}
	return written
}

// claimStems returns, for each template of each StatefulSet of g, the ID that
// the claims made from it have before their ordinals.
func claimStems(g *dependency.Graph) map[string]bool {
	stems := make(map[string]bool)
	for _, n := range g.Nodes {
		if n.GroupKind != statefulSetKind {
			continue
		}
		for _, obj := range g.Objects(n.Ref) {
			for _, template := range mappingsAt(obj.Object, []string{"spec", "volumeClaimTemplates"}) {
				name, _, _ := unstructured.NestedString(template, "metadata", "name")
				claim := dependency.Ref{GroupKind: claimKind, Namespace: n.Namespace, Name: name + "-" + n.Name}
				stems[claim.ID()] = true
			}
		}
	}
	return stems
}

// writes reports whether the input of r writes name, which f asks for, or makes
// the claim of that name.
func (r Report) writes(f Finding, name string) bool {
	// Kubernetes writes an ordinal without a sign or a leading zero.
	stem, ordinal, _ := strings.CutLast(f.To, "-")
	n, err := strconv.Atoi(ordinal)
	return r.laterWritten[name] || r.claimStems[stem] && err == nil && strconv.Itoa(n) == ordinal
}

// placeholderSpans returns where each "${...}" of s starts and ends. Braces may
// nest in one, and one that is not closed takes the rest of s.
func placeholderSpans(s string) [][2]int {
	var spans [][2]int
	for at := 0; ; {
		start := strings.Index(s[at:], "${")
		if start < 0 {
			return spans
		}
		start += at
		end := start + len("${")
		for depth := 1; end < len(s) && depth > 0; end++ {
			switch s[end] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		spans = append(spans, [2]int{start, end})
		at = end
	}
}

// couldBecome reports whether declared can turn into asked when each "${...}" of
// it is filled in, with any text or none. A name without one cannot.
func couldBecome(declared, asked string) bool {
	spans := placeholderSpans(declared)
	if len(spans) == 0 {
		return false
	}
	rest, fits := strings.CutPrefix(asked, declared[:spans[0][0]])
	for i := 1; fits && i < len(spans); i++ {
		_, rest, fits = strings.Cut(rest, declared[spans[i-1][1]:spans[i][0]])
	}
	return fits && strings.HasSuffix(rest, declared[spans[len(spans)-1][1]:])
}

// maskPlaceholders returns s with each "${...}" written over, byte for byte, so
// that nothing inside one is taken for a separator.
func maskPlaceholders(s string) string {
	masked := []byte(s)
	for _, span := range placeholderSpans(s) {
		for i := span[0]; i < span[1]; i++ {
			masked[i] = '_'
		}
	}
	return string(masked)
}
