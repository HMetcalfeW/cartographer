package parser

import (
	"bytes"
	"maps"
	"reflect"
	"slices"

	yamlv3 "go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// replacedByMerge returns the key whose value a `<<` of the first document of
// piece takes the place of, which drops an object or changes what names one, or
// "": yaml lets a `<<` that follows a key replace its value. yaml/v2 leaves
// merged pairs out of what it gives as written, so the nodes of yaml/v3 tell
// where each pair comes from. read is the document as the decoder has it.
func replacedByMerge(piece []byte, read map[string]any) string {
	// There is no `<<` without this byte, in UTF-16 either.
	if bytes.IndexByte(piece, '<') < 0 {
		return ""
	}
	// What only yaml/v2 can read is not checked.
	root := rootNode(piece)
	if root == nil {
		return ""
	}
	return objectReplacedByMerge(root, read)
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

// objectReplacedByMerge is replacedByMerge for one object, and the items of the
// list that it may be.
func objectReplacedByMerge(object *yamlv3.Node, read any) string {
	object = resolved(object)
	if object.Kind != yamlv3.MappingNode {
		return ""
	}
	fields, _ := read.(map[string]any)
	list := isList(&unstructured.Unstructured{Object: fields})

	if key := replacedKey(object, "apiVersion", "kind", "metadata"); key != "" {
		return key
	}
	kept := readFields(object)
	if dropsItems(object, kept["items"], fields, list) {
		return "items"
	}
	if metadata := kept["metadata"]; metadata != nil {
		if key := replacedKey(metadata, identityKeys...); key != "" {
			return "metadata." + key
		}
	}
	if list && kept["items"] != nil {
		return itemReplacedByMerge(kept["items"], fields["items"])
	}
	return ""
}

func itemReplacedByMerge(items *yamlv3.Node, read any) string {
	entries := resolved(items).Content
	kept, _ := read.([]any)
	for i := range min(len(entries), len(kept)) {
		if key := objectReplacedByMerge(entries[i], kept[i]); key != "" {
			return key
		}
	}
	return ""
}

// saysNothing reports whether value, as the decoder reads it, is empty or a
// mapping of nothing but such values, so that a `<<` may give another.
func saysNothing(value any) bool {
	fields, ok := value.(map[string]any)
	if !ok {
		return isEmpty(value)
	}
	for _, field := range fields {
		if !saysNothing(field) {
			return false
		}
	}
	return true
}

// replacedKey returns the first of keys of a mapping whose value a `<<` takes
// the place of, or "": the value written for it, or, where none or an empty one
// is written, the value that an earlier `<<` gives.
func replacedKey(mapping *yamlv3.Node, keys ...string) string {
	mapping = resolved(mapping)
	if mapping.Kind != yamlv3.MappingNode {
		return ""
	}
	written, kept := writtenFields(mapping), readFields(mapping)
	isSet := func(value any) bool { return !saysNothing(value) }
	for _, key := range keys {
		value := written[key]
		if value == nil || saysNothing(valueOf(value)) {
			if mergesDisagree(mapping, key, isSet) {
				return key
			}
			continue
		}
		// What is written is read unless a `<<` follows it.
		if !sameValue(value, kept[key]) {
			return key
		}
	}
	return ""
}

// dropsItems reports whether the decoder, which reads kept for `items`, leaves
// out objects of the written ones or, where none or empty ones are written, of
// those that one `<<` gives and another replaces. object is the mapping as the
// decoder reads it.
func dropsItems(mapping, kept *yamlv3.Node, object map[string]any, list bool) bool {
	if kept == nil {
		return false
	}
	loses := func(items any) bool { return losesItems(items, object, list) }
	if written := writtenFields(mapping)["items"]; written != nil {
		if value := valueOf(written); !saysNothing(value) {
			return !sameValue(written, kept) && loses(value)
		}
	}
	return mergesDisagree(mapping, "items", loses)
}

// mergesDisagree reports whether, after a `<<` of mapping has given key a value
// that counts, another `<<` gives it a different one.
func mergesDisagree(mapping *yamlv3.Node, key string, counts func(any) bool) bool {
	var held any
	holds := false
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if !isMergeKey(mapping.Content[i]) {
			continue
		}
		given := readFields(mapping.Content[i+1])[key]
		if given == nil {
			continue
		}
		value := valueOf(given)
		if holds && !reflect.DeepEqual(held, value) {
			return true
		}
		if !holds && counts(value) {
			held, holds = value, true
		}
	}
	return false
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
