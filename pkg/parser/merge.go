package parser

import (
	"bytes"
	"maps"
	"slices"

	yamlv3 "go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// mergeReplaces reports whether a `<<` of the first document of piece drops an
// object: yaml lets one that follows a key replace its value. yaml/v2 leaves
// merged pairs out of what it gives as written, so the nodes of yaml/v3 tell
// where each pair comes from. read is the document as the decoder has it.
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

	written := map[string]*yamlv3.Node{}
	var items *yamlv3.Node
	for i := 0; i+1 < len(object.Content); i += 2 {
		key, value := object.Content[i], object.Content[i+1]
		if !isMergeKey(key) {
			name := resolved(key).Value
			written[name] = value
			if name == "items" {
				items = value
			}
			continue
		}
		merged := readFields(value)
		if replacesWritten(written, merged, fields, list) {
			return true
		}
		if merged["items"] != nil {
			items = merged["items"]
		}
	}
	return list && items != nil && itemReplacedByMerge(items, fields["items"])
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

// replacesWritten reports whether merged, which follows the pairs in written,
// takes the place of their metadata, or of the items of a list.
func replacesWritten(written, merged map[string]*yamlv3.Node, object map[string]any, list bool) bool {
	if written["metadata"] != nil && merged["metadata"] != nil {
		return true
	}
	return written["items"] != nil && merged["items"] != nil && losesItems(valueOf(written["items"]), object, list)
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
