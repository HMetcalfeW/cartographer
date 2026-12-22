package parser

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const (
	bufferBytes = 4096
	listKind    = "List"
)

// ParseYAML parses raw YAML or JSON bytes (potentially multi-document) and
// returns the Kubernetes objects it contains. Empty and comment-only documents
// are skipped, List documents are flattened into their items, and any decode or
// validation failure is reported with its 1-based document number, as is an
// object that a missing `---` would silently drop. The number counts YAML
// documents as the decoder splits them (empty documents included), not file
// lines.
func ParseYAML(data []byte) ([]*unstructured.Unstructured, error) {
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), bufferBytes)

	var objs []*unstructured.Unstructured
	for n := 1; ; n++ {
		var doc any
		if err := decoder.Decode(&doc); err != nil {
			if !errors.Is(err, io.EOF) {
				return nil, fmt.Errorf("document %d: %w", n, err)
			}
			// Checked last, so that input the decoder rejects keeps its own error.
			if err := checkLostObjects(data); err != nil {
				return nil, err
			}
			return objs, nil
		}
		if doc == nil {
			continue
		}

		obj, ok := doc.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("document %d: expected a mapping, got %T", n, doc)
		}
		if len(obj) == 0 {
			continue
		}

		var err error
		if objs, err = appendObject(objs, obj, fmt.Sprintf("document %d", n)); err != nil {
			return nil, err
		}
	}
}

// appendObject validates obj and appends it to objs, expanding List kinds
// into their items. where prefixes errors so they point at the offending input.
func appendObject(objs []*unstructured.Unstructured, obj map[string]any, where string) ([]*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{Object: obj}

	if u.GetKind() == "" {
		return nil, fmt.Errorf("%s: missing kind", where)
	}
	if u.GetAPIVersion() == "" {
		return nil, fmt.Errorf("%s: %s is missing apiVersion", where, u.GetKind())
	}

	if isList(u) {
		return appendListItems(objs, u, where)
	}

	if u.GetName() == "" {
		gn := u.GetGenerateName()
		if gn == "" {
			return nil, fmt.Errorf("%s: %s is missing metadata.name", where, u.GetKind())
		}
		u.SetName(gn + "*")
	}
	return append(objs, u), nil
}

func appendListItems(objs []*unstructured.Unstructured, list *unstructured.Unstructured, where string) ([]*unstructured.Unstructured, error) {
	if list.Object["items"] == nil {
		return objs, nil
	}
	items, _, err := unstructured.NestedSlice(list.Object, "items")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", where, err)
	}

	for i, item := range items {
		itemWhere := fmt.Sprintf("%s: %s item %d", where, list.GetKind(), i+1)
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: expected a mapping, got %T", itemWhere, item)
		}
		fillFromList(m, list)
		objs, err = appendObject(objs, m, itemWhere)
		if err != nil {
			return nil, err
		}
	}
	return objs, nil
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
// generateName, so a *List kind with either is an ordinary custom resource; a
// plain List is always one.
func isList(u *unstructured.Unstructured) bool {
	kind := u.GetKind()
	return kind == listKind || strings.HasSuffix(kind, listKind) && u.GetName() == "" && u.GetGenerateName() == ""
}
