package check

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/internal/printable"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const ignoreAnnotation = "cartographer/ignore-missing"

// readIgnores collects the ignore entries of every declared object and returns
// a warning for each entry that cannot be read. All objects are read, not only
// those with a broken reference, so a mistake shows before it matters. Of an
// object declared twice only the first copy is read.
func (c *checker) readIgnores(g *dependency.Graph) []string {
	var warnings []string
	for _, n := range g.Nodes {
		obj := g.Object(n.Ref)
		if obj == nil || c.excluded(n.Ref) {
			continue
		}
		patterns, errs := parseIgnores(obj)
		c.ignores[n.Ref] = patterns
		for _, err := range errs {
			warnings = append(warnings,
				printable.Text(fmt.Sprintf("%s: %s: %v", n.ID(), ignoreAnnotation, err)))
		}
	}
	return warnings
}

// parseIgnores reads the ignore entries on obj's own metadata.
func parseIgnores(obj *unstructured.Unstructured) ([]dependency.Pattern, []error) {
	// Not GetAnnotations, which drops them all if any one value is not a string.
	value, found, err := unstructured.NestedString(obj.Object, "metadata", "annotations", ignoreAnnotation)
	if err != nil {
		return nil, []error{fmt.Errorf("the value is not a string")}
	}
	if !found {
		return nil, nil
	}

	var patterns []dependency.Pattern
	var errs []error
	for _, entry := range strings.FieldsFunc(value, func(r rune) bool { return r == ';' || r == '\n' }) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		p, err := parseIgnore(entry)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		patterns = append(patterns, p)
	}
	return patterns, errs
}

// parseIgnore reads one "PATTERN: reason" entry. It splits at ": " because RBAC
// names contain ":".
func parseIgnore(entry string) (dependency.Pattern, error) {
	pattern, reason, _ := strings.Cut(entry, ": ")
	if strings.TrimSpace(reason) == "" {
		return dependency.Pattern{}, fmt.Errorf(`entry %q has no reason, want "PATTERN: reason"`, entry)
	}
	return dependency.ParsePattern(strings.TrimSpace(pattern))
}
