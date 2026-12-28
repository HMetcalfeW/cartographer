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
	// resourceListKind is the list that Kustomize and kpt functions exchange.
	resourceListKind = "ResourceList"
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
	// Here and not in checkObject, whose failures a folder skips over: a values
	// file may have such keys, but in an object they are another one.
	if err := checkMetadata(u); err != nil {
		return nil, fmt.Errorf("%s: %w", where, err)
	}

	if err := checkStringValues(u); err != nil {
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
		return missingName(u)
	}
	return nil
}

func missingName(u *unstructured.Unstructured) error {
	err := fmt.Errorf("%s is missing metadata.name", shownKind(u, "the object"))
	if _, items := u.Object["items"]; !items && strings.HasSuffix(u.GetKind(), listKind) {
		return fmt.Errorf("%w and has no `items`", err)
	}
	return err
}

// checkMetadata reports an object whose metadata holds what only an object has,
// as when the next one is indented below it, and a list whose `items` are there.
// Neither ObjectMeta nor ListMeta has such a field.
func checkMetadata(u *unstructured.Unstructured) error {
	metadata, _ := u.Object["metadata"].(map[string]any)
	for _, field := range []string{"apiVersion", "kind", "metadata"} {
		if _, ok := metadata[field]; ok {
			return fmt.Errorf("%s has `kind`, `apiVersion` or `metadata` inside its metadata: is an object indented, or a `---` missing?",
				shownKind(u, "the object"))
		}
	}
	if strings.HasSuffix(u.GetKind(), listKind) && mayHoldObjects(metadata["items"]) {
		return outsideItems(u)
	}
	return nil
}

// checkStringValues reports a mapping where every value is a string, as when
// the next object is indented below: among the labels and annotations of an
// object, and the data of a ConfigMap or a Secret.
func checkStringValues(u *unstructured.Unstructured) error {
	metadata, _ := u.Object["metadata"].(map[string]any)
	for _, field := range []string{"labels", "annotations"} {
		if holdsMapping(metadata[field]) {
			return mappingAmongStrings(u, "metadata."+field)
		}
	}
	kind := u.GetKind()
	if u.GetAPIVersion() != "v1" || kind != "ConfigMap" && kind != "Secret" {
		return nil
	}
	for _, field := range []string{"data", "stringData", "binaryData"} {
		if holdsMapping(u.Object[field]) {
			return mappingAmongStrings(u, field)
		}
	}
	return nil
}

// holdsMapping reports whether values is a mapping with a mapping among its
// values.
func holdsMapping(values any) bool {
	mapping, _ := values.(map[string]any)
	for _, value := range mapping {
		if _, ok := value.(map[string]any); ok {
			return true
		}
	}
	return false
}

func mappingAmongStrings(u *unstructured.Unstructured, field string) error {
	return fmt.Errorf("%s has a mapping under `%s`, where only strings may stand: is an object indented, or a `---` missing?",
		shownKind(u, "the object"), field)
}

func outsideItems(list *unstructured.Unstructured) error {
	return fmt.Errorf("%s has entries outside `items`, which would be dropped", shownKind(list, "list"))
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
		return nil, fmt.Errorf("%s: %w", where, outsideItems(list))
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
// are not read. A list with a name, other than a List, may be an object of its
// own, so no mapping or list may stand beside its `items`. ListMeta has no list
// fields, so a list of objects in the metadata is an `items` that was indented.
// A list with a name has ObjectMeta, which has such fields, and checkMetadata
// looks for its `items`.
func holdsOutsideItems(list *unstructured.Unstructured) bool {
	lost := holdsObject
	if isNamed(list) && list.GetKind() != listKind {
		lost = mayHoldObjects
	}
	for field, value := range list.Object {
		if !isListField(list, field) && lost(value) {
			return true
		}
	}
	if metadata, ok := list.Object["metadata"].(map[string]any); ok {
		return !isNamed(list) && slices.ContainsFunc(slices.Collect(maps.Values(metadata)), isListOfObjects)
	}
	return isFilledList(list.Object["metadata"])
}

// holdsObject reports whether value is meant as an object, or holds one.
func holdsObject(value any) bool {
	mapping, ok := value.(map[string]any)
	if !ok {
		return isListOfObjects(value)
	}
	return looksLikeObject(mapping) || slices.ContainsFunc(slices.Collect(maps.Values(mapping)), holdsObject)
}

func isListOfObjects(value any) bool {
	entries, _ := value.([]any)
	return slices.ContainsFunc(entries, holdsObject)
}

// isListField reports whether field is one that list has beside its objects. A
// ResourceList also carries the configuration and the findings of a function.
func isListField(list *unstructured.Unstructured, field string) bool {
	switch field {
	case "apiVersion", "kind", "metadata", "items":
		return true
	case "functionConfig", "results":
		return list.GetKind() == resourceListKind
	}
	return false
}

func mayHoldObjects(value any) bool {
	mapping, ok := value.(map[string]any)
	return ok && len(mapping) > 0 || isFilledList(value)
}

func isFilledList(value any) bool {
	entries, ok := value.([]any)
	return ok && len(entries) > 0
}

// countObjects returns how many entries items has, and how many of them are
// meant as objects. A list with one object and no dash before it has that object
// for its `items`.
func countObjects(items any) (objects, entries int) {
	list := entriesOf(items)
	for _, entry := range list {
		if fields, _ := entry.(map[string]any); looksLikeObject(fields) {
			objects++
		}
	}
	return objects, len(list)
}

// entriesOf returns the entries of items. What is no list is its own entry.
func entriesOf(items any) []any {
	if list, ok := items.([]any); ok {
		return list
	}
	return []any{items}
}

// holdsNamedEntry reports whether an entry of items is named as an object is.
func holdsNamedEntry(items any) bool {
	return slices.ContainsFunc(entriesOf(items), func(entry any) bool {
		fields, _ := entry.(map[string]any)
		return isNamed(&unstructured.Unstructured{Object: fields})
	})
}

// looksLikeObject reports whether fields are those of an object, or of an item
// of a typed list, which may have metadata alone. A reference to an object can
// have apiVersion and kind too, but beside a name, which an object has in its
// metadata.
func looksLikeObject(fields map[string]any) bool {
	if _, ok := fields["metadata"].(map[string]any); ok {
		return true
	}
	_, kind := fields["kind"]
	_, apiVersion := fields["apiVersion"]
	_, name := fields["name"]
	return kind && apiVersion && !name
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
// generateName, so a *List kind with either is an ordinary custom resource
// unless isNamedList says otherwise, as is one that has fields of its own and no
// `items`. A List of Kubernetes is always one; custom resources have the kind
// too, and are judged as any other *List.
func isList(u *unstructured.Unstructured) bool {
	kind := u.GetKind()
	if kind == listKind && inKubernetesGroup(u) {
		return true
	}
	if !strings.HasSuffix(kind, listKind) {
		return false
	}
	if isNamed(u) {
		return isNamedList(u)
	}
	_, items := u.Object["items"]
	return items || !hasOwnFields(u)
}

// isNamedList reports whether u, a *List with a name, holds objects to take. In
// a group of Kubernetes one entry meant as an object is enough: an entry beside
// it that is none is then an error, and the object is not lost. So is one in
// another field where `items` has no entries, which is then refused. A kind of
// another group is a custom resource unless it is nothing but a list of objects
// and one of them is named: entries can be shaped like objects and be none. A
// nameless one beside a named one is then an error.
func isNamedList(u *unstructured.Unstructured) bool {
	objects, entries := countObjects(u.Object["items"])
	if inKubernetesGroup(u) {
		return objects > 0 || !holdsEntries(u.Object["items"]) && holdsMisplacedObjects(u)
	}
	return holdsNamedEntry(u.Object["items"]) && objects == entries && !hasContent(u)
}

// holdsMisplacedObjects reports whether a field that no list has holds a named
// object, as a misspelled `items` does. Entries without a name may only be shaped
// like objects. A `spec` and a `status`, which have metadata of their own at
// times, are those of a custom resource.
func holdsMisplacedObjects(u *unstructured.Unstructured) bool {
	for field, value := range u.Object {
		if isListField(u, field) || field == "spec" || field == "status" {
			continue
		}
		if holdsNamedEntry(value) {
			return true
		}
	}
	return false
}

// inKubernetesGroup is dependency.BuiltInGroup for the group of u: the core
// group, one without a dot, or one under k8s.io.
func inKubernetesGroup(u *unstructured.Unstructured) bool {
	group := u.GroupVersionKind().Group
	return !strings.Contains(group, ".") || strings.HasSuffix(group, ".k8s.io")
}

// hasContent reports whether a field that no list has is set to something.
func hasContent(u *unstructured.Unstructured) bool {
	for field, value := range u.Object {
		if !isListField(u, field) && !isEmpty(value) {
			return true
		}
	}
	return false
}

func isEmpty(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// isNamed reports whether u sets a name or a generateName, be it no string.
func isNamed(u *unstructured.Unstructured) bool {
	return u.GetName() != "" || u.GetGenerateName() != "" || nonStringField(u, "name", "generateName") != ""
}

// hasOwnFields reports whether u sets anything that an empty list does not.
func hasOwnFields(u *unstructured.Unstructured) bool {
	for field := range u.Object {
		if !isListField(u, field) {
			return true
		}
	}
	return false
}
