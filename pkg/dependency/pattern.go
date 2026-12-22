package dependency

import (
	"fmt"
	"path"
	"strings"
)

// Pattern is "name", "Kind/name" or "namespace/Kind/name". Each part is a
// path.Match glob, and an omitted part matches anything. The kind is matched
// without case, against "Kind.group" when it has a ".".
type Pattern struct {
	entry                 string
	namespace, kind, name string
}

// ParsePattern reads one pattern.
func ParsePattern(entry string) (Pattern, error) {
	parts := strings.Split(entry, "/")
	if len(parts) > 3 {
		return Pattern{}, fmt.Errorf("invalid pattern %q: more than three parts", entry)
	}
	for _, part := range parts {
		if part == "" {
			return Pattern{}, fmt.Errorf("invalid pattern %q: empty part", entry)
		}
		// Matching against "" still checks the syntax of the whole part.
		if _, err := path.Match(part, ""); err != nil {
			return Pattern{}, fmt.Errorf("invalid pattern %q: %w", entry, err)
		}
	}

	full := []string{"*", "*", "*"}
	copy(full[len(full)-len(parts):], parts)
	return Pattern{entry: entry, namespace: full[0], kind: strings.ToLower(full[1]), name: full[2]}, nil
}

// Matches reports whether r fits the pattern.
func (p Pattern) Matches(r Ref) bool {
	// "*" would match an empty namespace, but so would "**"; only the former
	// is meant to reach objects that have none.
	if r.Namespace == "" && p.namespace != "*" {
		return false
	}
	kind := r.Kind
	if strings.Contains(p.kind, ".") {
		kind = r.GroupKind.String()
	}
	return glob(p.namespace, r.Namespace) && glob(p.kind, strings.ToLower(kind)) && glob(p.name, r.Name)
}

// String returns the entry the pattern was parsed from.
func (p Pattern) String() string { return p.entry }

// glob is path.Match for a pattern that ParsePattern has already validated.
func glob(pattern, s string) bool {
	ok, err := path.Match(pattern, s)
	return err == nil && ok
}
