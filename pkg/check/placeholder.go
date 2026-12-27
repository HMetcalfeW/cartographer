package check

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// partName is a key, port or listener name that the object with an ID declares.
type partName struct{ object, name string }

// partValue is the name of the key, port or listener that f is about, or "".
func (f Finding) partValue() string { return cmp.Or(f.Key, f.Port, f.Section) }

// declaredLater returns the names of parts that objects of g declare and that are
// filled in later.
func (c *checker) declaredLater(g *dependency.Graph) map[partName]bool {
	later := make(map[partName]bool)
	for _, n := range g.Nodes {
		for _, obj := range g.Objects(n.Ref) {
			for _, name := range declaredNames(n.GroupKind, obj) {
				if c.filledLater(name) {
					later[partName{n.ID(), name}] = true
				}
			}
		}
	}
	return later
}

// declaredNames returns the names of the keys of obj, which is of kind gk, of
// the ports of its containers or Service, and of its listeners.
func declaredNames(gk schema.GroupKind, obj *unstructured.Unstructured) []string {
	var names []string
	for _, field := range keyFields[gk] {
		keys, _ := obj.Object[field].(map[string]any)
		names = slices.AppendSeq(names, maps.Keys(keys))
	}
	pods := podSpec(obj)
	named := slices.Concat(
		mappingsAt(pods, []string{"containers", "ports"}), mappingsAt(pods, []string{"initContainers", "ports"}),
		mappingsAt(obj.Object, []string{"spec", "ports"}), mappingsAt(obj.Object, []string{"spec", "listeners"}))
	for _, part := range named {
		name, _ := part["name"].(string)
		names = append(names, name)
	}
	return names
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
