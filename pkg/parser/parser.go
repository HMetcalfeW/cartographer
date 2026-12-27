package parser

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const (
	bufferBytes = 4096
	listKind    = "List"
)

// ParseYAML parses raw YAML or JSON bytes (potentially multi-document) and
// returns the Kubernetes objects it contains, and where in data each of them is.
// Empty and comment-only documents are skipped, List documents are flattened
// into their items, and any decode or validation failure is reported with its
// 1-based document number, as is an object that a missing `---` would silently
// drop. The number counts YAML documents as the decoder splits them (empty
// documents included), not file lines. No error quotes a value of the input. A
// kind is named only if it is a plain word, though such a word cannot be told
// from a value.
func ParseYAML(data []byte) ([]*unstructured.Unstructured, Sources, error) {
	return parseDocuments(data, "", func(why error) error { return why })
}

// decodeError marks input that is not valid YAML or JSON, as opposed to valid
// input that does not describe objects.
type decodeError struct{ error }

func (e decodeError) Unwrap() error { return e.error }

// parseDocuments does the work of ParseYAML; file is what the sources name. A
// document that is not a Kubernetes object goes to reject, which returns an
// error to stop there or nil to carry on without the document. Items of a List
// never go to reject.
func parseDocuments(data []byte, file string, reject func(why error) error) ([]*unstructured.Unstructured, Sources, error) {
	data = commentPreludes(data)
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), bufferBytes)

	var objs []*unstructured.Unstructured
	var spans []span
	for n := 1; ; n++ {
		var doc any
		if err := decoder.Decode(&doc); err != nil {
			if !errors.Is(err, io.EOF) {
				return nil, nil, decodeError{fmt.Errorf("document %d: %w", n, explain(withoutInput(err)))}
			}
			// Checked last, so that input the decoder rejects keeps its own error.
			rest, starts := yamlPart(data)
			if err := checkLostObjects(data, rest, starts); err != nil {
				return nil, nil, err
			}
			return objs, sourcesOf(objs, spans, newLocator(data, rest, starts), file), nil
		}
		if doc == nil {
			continue
		}

		obj, ok := doc.(map[string]any)
		if ok && len(obj) == 0 {
			continue
		}

		var why error
		if ok {
			why = checkObject(&unstructured.Unstructured{Object: obj})
		} else {
			why = notMapping(doc)
		}
		if why != nil {
			if err := reject(fmt.Errorf("document %d: %w", n, why)); err != nil {
				return nil, nil, err
			}
			continue
		}

		var err error
		if objs, err = appendObject(objs, obj, fmt.Sprintf("document %d", n)); err != nil {
			return nil, nil, err
		}
		spans = append(spans, span{document: n, end: len(objs)})
	}
}

// appendObject validates obj and appends it to objs, expanding List kinds
// into their items. where prefixes errors so they point at the offending input.
func appendObject(objs []*unstructured.Unstructured, obj map[string]any, where string) ([]*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{Object: obj}

	if err := checkObject(u); err != nil {
		return nil, fmt.Errorf("%s: %w", where, err)
	}

	if isList(u) {
		return appendListItems(objs, u, where)
	}

	if u.GetName() == "" {
		u.SetName(u.GetGenerateName() + "*")
	}
	return append(objs, u), nil
}

func notMapping(value any) error {
	return fmt.Errorf("expected a mapping, got %s", shape(value))
}

// shape names what value is without quoting it.
func shape(value any) string {
	switch value.(type) {
	case []any:
		return "a list"
	case map[string]any:
		return "a mapping"
	}
	return "a single value"
}

// checkObject reports what keeps u from being a Kubernetes object or a List.
func checkObject(u *unstructured.Unstructured) error {
	if u.GetKind() == "" {
		return errors.New("missing kind")
	}
	if u.GetAPIVersion() == "" {
		return fmt.Errorf("%s is missing apiVersion", shownKind(u, "the object"))
	}
	if isList(u) {
		return nil
	}
	if field := nonStringField(u, "namespace", "name", "generateName"); field != "" {
		return fmt.Errorf("%s has a metadata.%s that is not a string; quote it", shownKind(u, "the object"), field)
	}
	if u.GetName() == "" && u.GetGenerateName() == "" {
		return fmt.Errorf("%s is missing metadata.name", shownKind(u, "the object"))
	}
	return nil
}

// nonStringField returns the first of fields that the metadata of u sets to
// something other than a string, which the API server refuses. The getters of u
// read such a value as "": an unquoted `namespace: y` is a boolean, and would
// put the object in the default namespace.
func nonStringField(u *unstructured.Unstructured, fields ...string) string {
	metadata, _ := u.Object["metadata"].(map[string]any)
	for _, field := range fields {
		if _, ok := metadata[field].(string); !ok && metadata[field] != nil {
			return field
		}
	}
	return ""
}

func appendListItems(objs []*unstructured.Unstructured, list *unstructured.Unstructured, where string) ([]*unstructured.Unstructured, error) {
	if _, ok := list.Object["items"]; !ok && hasOwnFields(list) {
		return nil, fmt.Errorf("%s: %s has no `items`, so what it holds would be dropped", where, shownKind(list, "list"))
	}
	if holdsOutsideItems(list) {
		return nil, fmt.Errorf("%s: %s has entries outside `items`, which would be dropped", where, shownKind(list, "list"))
	}
	if list.Object["items"] == nil {
		return objs, nil
	}
	// Not unstructured.NestedSlice, whose error quotes the value.
	items, ok := list.Object["items"].([]any)
	if !ok {
		return nil, fmt.Errorf("%s: %s items: expected a list, got %s", where, shownKind(list, "list"), shape(list.Object["items"]))
	}

	for i, item := range items {
		itemWhere := fmt.Sprintf("%s: %s item %d", where, shownKind(list, "list"), i+1)
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: %w", itemWhere, notMapping(item))
		}
		fillFromList(m, list)
		var err error
		objs, err = appendObject(objs, m, itemWhere)
		if err != nil {
			return nil, err
		}
	}
	return objs, nil
}

// holdsOutsideItems reports whether list holds what may be objects where they
// are not read. ListMeta has no list fields, so a list in the metadata is an
// `items` that was indented.
func holdsOutsideItems(list *unstructured.Unstructured) bool {
	for field, value := range list.Object {
		if field == "metadata" || field == "items" {
			continue
		}
		if mapping, ok := value.(map[string]any); ok && len(mapping) > 0 || isFilledList(value) {
			return true
		}
	}
	if metadata, ok := list.Object["metadata"].(map[string]any); ok {
		return slices.ContainsFunc(slices.Collect(maps.Values(metadata)), isFilledList)
	}
	return isFilledList(list.Object["metadata"])
}

func isFilledList(value any) bool {
	entries, ok := value.([]any)
	return ok && len(entries) > 0
}

// fillFromList gives an item of a typed list, such as DeploymentList, the kind
// and apiVersion that raw API responses leave out.
func fillFromList(item map[string]any, list *unstructured.Unstructured) {
	kind := strings.TrimSuffix(list.GetKind(), listKind)
	if kind == "" {
		return
	}
	if item["kind"] == nil {
		item["kind"] = kind
	}
	if item["apiVersion"] == nil {
		item["apiVersion"] = list.GetAPIVersion()
	}
}

// isList reports whether u is a list to flatten. List metadata has no name or
// generateName, so a *List kind with either is an ordinary custom resource, as
// is one that has fields of its own and no `items`. A plain List is always one.
func isList(u *unstructured.Unstructured) bool {
	kind := u.GetKind()
	if kind == listKind {
		return true
	}
	if !strings.HasSuffix(kind, listKind) || u.GetName() != "" || u.GetGenerateName() != "" ||
		nonStringField(u, "name", "generateName") != "" {
		return false
	}
	_, items := u.Object["items"]
	return items || !hasOwnFields(u)
}

// hasOwnFields reports whether u sets anything that an empty list does not.
func hasOwnFields(u *unstructured.Unstructured) bool {
	for field := range u.Object {
		switch field {
		case "apiVersion", "kind", "metadata":
		default:
			return true
		}
	}
	return false
}
