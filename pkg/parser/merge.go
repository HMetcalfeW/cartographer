package parser

import (
	"bytes"
	"maps"
	"reflect"
	"slices"

	yamlv3 "go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// mergeReplaces reports whether a `<<` of the first document of piece drops an
// object, or changes what names one: yaml lets a `<<` that follows a key replace
// its value. yaml/v2 leaves merged pairs out of what it gives as written, so the
// nodes of yaml/v3 tell where each pair comes from. read is the document as the
// decoder has it.
func mergeReplaces(piece []byte, read map[string]any) bool {
	// There is no `<<` without this byte, in UTF-16 either.
	if bytes.IndexByte(piece, '<') < 0 {
		return false
	}
	root := rootNode(piece)
	// What only yaml/v2 can read is not checked.
	return root != nil && objectReplacedByMerge(root, read)
}

// rootNode returns the node of the first document of piece, or nil. yaml/v3
// fails on some stray text after that document, which the decoder leaves unread,
// so it is then given only what comes before a `...` or a directive.
func rootNode(piece []byte) *yamlv3.Node {
	if root, err := parseRoot(piece); err == nil {
		return root
	}
	offset := 0
	for _, line := range yamlLines(piece) {
		if _, marker := afterMarker(bytes.TrimRightFunc(line, isBreak)); marker || isDirective(line) {
			// A directive's line can also be part of a quoted scalar.
			if root, err := parseRoot(piece[:offset]); err == nil && root != nil {
				return root
			}
		}
		offset += len(line)
	}
	return nil
}

func parseRoot(text []byte) (*yamlv3.Node, error) {
	var document yamlv3.Node
	if err := yamlv3.Unmarshal(text, &document); err != nil || len(document.Content) == 0 {
		return nil, err
	}
	return document.Content[0], nil
}

// objectReplacedByMerge is mergeReplaces for one object, and the items of the
// list that it may be.
func objectReplacedByMerge(object *yamlv3.Node, read any) bool {
	object = resolved(object)
	if object.Kind != yamlv3.MappingNode {
		return false
	}
	fields, _ := read.(map[string]any)
	list := isList(&unstructured.Unstructured{Object: fields})

	kept := readFields(object)
	if changesWritten(object, "apiVersion", "kind", "metadata") || dropsItems(object, kept["items"], fields, list) {
		return true
	}
	if metadata := kept["metadata"]; metadata != nil && changesWritten(metadata, "name", "generateName", "namespace") {
		return true
	}
	return list && kept["items"] != nil && itemReplacedByMerge(kept["items"], fields["items"])
}

func itemReplacedByMerge(items *yamlv3.Node, read any) bool {
	entries := resolved(items).Content
	kept, _ := read.([]any)
	for i := range min(len(entries), len(kept)) {
		if objectReplacedByMerge(entries[i], kept[i]) {
			return true
		}
	}
	return false
}

// changesWritten reports whether the decoder reads one of keys of a mapping
// with a value other than the one written for it: a later `<<` gave another.
func changesWritten(mapping *yamlv3.Node, keys ...string) bool {
	mapping = resolved(mapping)
	if mapping.Kind != yamlv3.MappingNode {
		return false
	}
	written, kept := writtenFields(mapping), readFields(mapping)
	return slices.ContainsFunc(keys, func(key string) bool {
		return written[key] != nil && !sameValue(written[key], kept[key])
	})
}

// dropsItems reports whether the decoder, which reads kept for `items`, leaves
// out objects of the written ones or, where none are written, of those that one
// of several `<<` keys gives. object is the mapping as the decoder reads it.
func dropsItems(mapping, kept *yamlv3.Node, object map[string]any, list bool) bool {
	if kept == nil {
		return false
	}
	given := []*yamlv3.Node{writtenFields(mapping)["items"]}
	if given[0] == nil {
		given = mergedItems(mapping)
	}
	return slices.ContainsFunc(given, func(items *yamlv3.Node) bool {
		return !sameValue(items, kept) && losesItems(valueOf(items), object, list)
	})
}

// writtenFields returns the pairs of a mapping but for its `<<` keys.
func writtenFields(mapping *yamlv3.Node) map[string]*yamlv3.Node {
	fields := map[string]*yamlv3.Node{}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if key := mapping.Content[i]; !isMergeKey(key) {
			fields[resolved(key).Value] = mapping.Content[i+1]
		}
	}
	return fields
}

// mergedItems returns the `items` that each `<<` key of a mapping gives.
func mergedItems(mapping *yamlv3.Node) []*yamlv3.Node {
	var given []*yamlv3.Node
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if !isMergeKey(mapping.Content[i]) {
			continue
		}
		if items := readFields(mapping.Content[i+1])["items"]; items != nil {
			given = append(given, items)
		}
	}
	return given
}

// sameValue reports whether the decoder reads two nodes alike.
func sameValue(a, b *yamlv3.Node) bool {
	return a == b || reflect.DeepEqual(valueOf(a), valueOf(b))
}

// readFields returns the pairs of a mapping as the decoder reads them, or those
// that a `<<` with a list of mappings supplies, where the first one wins.
func readFields(node *yamlv3.Node) map[string]*yamlv3.Node {
	node = resolved(node)
	fields := map[string]*yamlv3.Node{}
	if node.Kind == yamlv3.SequenceNode {
		for _, entry := range slices.Backward(node.Content) {
			maps.Copy(fields, readFields(entry))
		}
		return fields
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if key := node.Content[i]; isMergeKey(key) {
			maps.Copy(fields, readFields(node.Content[i+1]))
		} else {
			fields[resolved(key).Value] = node.Content[i+1]
		}
	}
	return fields
}

// valueOf is node as the decoder reads it. Node.Decode would fail on a mapping
// that repeats a key.
func valueOf(node *yamlv3.Node) any {
	node = resolved(node)
	switch node.Kind {
	case yamlv3.SequenceNode:
		entries := make([]any, len(node.Content))
		for i, entry := range node.Content {
			entries[i] = valueOf(entry)
		}
		return entries
	case yamlv3.MappingNode:
		fields := map[string]any{}
		for key, value := range readFields(node) {
			fields[key] = valueOf(value)
		}
		return fields
	}
	var value any
	// A scalar that its tag does not fit holds nothing that is looked at.
	_ = node.Decode(&value)
	return value
}

// isMergeKey reports whether key is a `<<` that merges, not the string.
func isMergeKey(key *yamlv3.Node) bool {
	return key.Kind == yamlv3.ScalarNode && key.Value == "<<" && key.ShortTag() == "!!merge"
}

func resolved(node *yamlv3.Node) *yamlv3.Node {
	if node.Kind == yamlv3.AliasNode {
		return node.Alias
	}
	return node
}
