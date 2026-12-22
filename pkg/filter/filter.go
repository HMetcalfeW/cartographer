package filter

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	log "github.com/sirupsen/logrus"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// nameRule is one parsed excludeNames entry. Each field is a path.Match
// pattern, and the parts an entry omits are "*".
type nameRule struct {
	namespace string
	kind      string
	name      string
}

type rules struct {
	kinds map[string]bool
	names []nameRule
}

// Apply removes objects whose Kind matches any entry in excludeKinds
// (case-insensitive, no globs) or that match any entry in excludeNames.
// A names entry is "name", "Kind/name" or "namespace/Kind/name", with
// path.Match globs in each part; kind is case-insensitive, name and namespace
// are not. Invalid entries are warned about and match nothing.
// If both lists are empty, the input is returned unchanged.
func Apply(
	objs []*unstructured.Unstructured,
	excludeKinds []string,
	excludeNames []string,
) []*unstructured.Unstructured {
	if len(excludeKinds) == 0 && len(excludeNames) == 0 {
		return objs
	}

	logger := log.WithFields(log.Fields{
		"func":         "filter.Apply",
		"input":        len(objs),
		"excludeKinds": len(excludeKinds),
		"excludeNames": len(excludeNames),
	})
	logger.Debug("Applying exclusion filters")

	r := newRules(excludeKinds, excludeNames)
	result := make([]*unstructured.Unstructured, 0, len(objs))
	for _, obj := range objs {
		if reason, ok := r.excluded(obj); ok {
			log.WithFields(log.Fields{
				"func":   "filter.Apply",
				"id":     fmt.Sprintf("%s/%s", obj.GetKind(), obj.GetName()),
				"reason": reason,
			}).Debug("Excluded resource")
			continue
		}
		result = append(result, obj)
	}

	logger.WithFields(log.Fields{
		"excluded":  len(objs) - len(result),
		"remaining": len(result),
	}).Debug("Filter complete")

	return result
}

// newRules parses the exclusions once, so that an invalid entry is warned
// about once rather than for every object.
func newRules(excludeKinds, excludeNames []string) rules {
	r := rules{kinds: make(map[string]bool, len(excludeKinds))}
	for _, k := range excludeKinds {
		r.kinds[strings.ToLower(k)] = true
	}

	for _, entry := range excludeNames {
		rule, err := parseNameRule(entry)
		if err != nil {
			log.WithFields(log.Fields{
				"func":  "filter.newRules",
				"entry": entry,
			}).WithError(err).Warn("Ignoring invalid exclude.names entry")
			continue
		}
		r.names = append(r.names, rule)
	}

	return r
}

func parseNameRule(entry string) (nameRule, error) {
	parts := strings.Split(entry, "/")
	if len(parts) > 3 {
		return nameRule{}, errors.New("more than three parts")
	}
	for _, part := range parts {
		if part == "" {
			return nameRule{}, errors.New("empty part")
		}
		// Matching against "" still checks the syntax of the whole pattern.
		if _, err := path.Match(part, ""); err != nil {
			return nameRule{}, err
		}
	}

	full := []string{"*", "*", "*"}
	copy(full[len(full)-len(parts):], parts)
	return nameRule{namespace: full[0], kind: strings.ToLower(full[1]), name: full[2]}, nil
}

func (r rules) excluded(obj *unstructured.Unstructured) (string, bool) {
	if r.kinds[strings.ToLower(obj.GetKind())] {
		return "kind", true
	}
	if slices.ContainsFunc(r.names, func(n nameRule) bool { return n.matches(obj) }) {
		return "name", true
	}
	return "", false
}

func (n nameRule) matches(obj *unstructured.Unstructured) bool {
	namespace := obj.GetNamespace()
	// "*" would match an empty namespace, but so would "**"; only the former
	// is meant to reach objects that have none.
	if namespace == "" && n.namespace != "*" {
		return false
	}
	return glob(n.namespace, namespace) &&
		glob(n.kind, strings.ToLower(obj.GetKind())) &&
		glob(n.name, obj.GetName())
}

// glob is path.Match for a pattern that parseNameRule has already validated.
func glob(pattern, s string) bool {
	ok, err := path.Match(pattern, s)
	return err == nil && ok
}
