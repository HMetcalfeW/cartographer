package parser

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	yamlv2 "go.yaml.in/yaml/v2"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// repeatsObjectKey reports whether written, a document with every pair it is
// given, repeats a key in a way that drops an object. read is the same document
// as the decoder has it. A repeated `kind` or `metadata` is two objects run
// together, and a repeated `items` of a list takes the earlier items with it.
func repeatsObjectKey(written, read any) bool {
	fields, ok := written.(yamlv2.MapSlice)
	if !ok {
		return false
	}
	object, _ := read.(map[string]any)
	u := &unstructured.Unstructured{Object: object}
	list := isList(u)
	listSuffix := strings.HasSuffix(u.GetKind(), listKind)

	seen := map[string]bool{}
	var items any
	for _, field := range fields {
		key, _ := field.Key.(string)
		if key != "kind" && key != "metadata" && key != "items" {
			continue
		}
		// read has the last `items`, which may hold no object where an earlier one does.
		if seen[key] && (key != "items" || holdsEntries(items) && (list || listSuffix && writtenObjects(items))) {
			return true
		}
		seen[key] = true
		if key == "items" {
			items = field.Value
		}
	}
	return list && itemRepeatsObjectKey(items, object["items"])
}

func itemRepeatsObjectKey(written, read any) bool {
	entries, _ := written.([]any)
	kept, _ := read.([]any)
	for i := range min(len(entries), len(kept)) {
		if repeatsObjectKey(entries[i], kept[i]) {
			return true
		}
	}
	return false
}

// writtenObjects is holdsObjects for `items` as written.
func writtenObjects(items any) bool {
	entries, _ := items.([]any)
	return slices.ContainsFunc(entries, func(entry any) bool {
		pairs, _ := entry.(yamlv2.MapSlice)
		fields := map[string]any{}
		for _, pair := range pairs {
			if key, ok := pair.Key.(string); ok {
				fields[key] = pair.Value
			}
		}
		return looksLikeObject(fields)
	})
}

// holdsEntries reports whether a value of `items` can hold an object.
func holdsEntries(items any) bool {
	entries, ok := items.([]any)
	return items != nil && (!ok || len(entries) > 0)
}

// repeatsJSONKey is repeatsObjectKey for the value that data begins with, which
// the decoder reads as JSON.
func repeatsJSONKey(data []byte) bool {
	var read map[string]any
	// Only an object fits a map, and no other value has keys.
	_ = json.NewDecoder(bytes.NewReader(data)).Decode(&read)

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	written, err := writtenJSON(decoder)
	return err != nil || repeatsObjectKey(written, read)
}

// writtenJSON reads the next value with every pair of its objects, as yaml/v2
// reads a mapping into a MapSlice.
func writtenJSON(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') && token != json.Delim('[') {
		return token, err
	}

	var fields yamlv2.MapSlice
	var entries []any
	for decoder.More() {
		var key any
		if token == json.Delim('{') {
			if key, err = decoder.Token(); err != nil {
				return nil, err
			}
		}
		value, err := writtenJSON(decoder)
		if err != nil {
			return nil, err
		}
		if key == nil {
			entries = append(entries, value)
		} else {
			fields = append(fields, yamlv2.MapItem{Key: key, Value: value})
		}
	}
	// The closing bracket.
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if token == json.Delim('{') {
		return fields, nil
	}
	return entries, nil
}
