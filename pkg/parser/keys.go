package parser

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"

	yamlv2 "go.yaml.in/yaml/v2"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// identityKeys are the keys of `metadata` that name an object.
var identityKeys = []string{"name", "generateName", "namespace"}

// repeatedKey returns the key that written, a document with every pair it is
// given, repeats in a way that drops an object, or "". read is the same document
// as the decoder has it. A repeated `kind` or `metadata` is two objects run
// together, a repeated `items` of a list takes the earlier items with it, and a
// second value in `metadata` for what names the object takes the first one's place.
func repeatedKey(written, read any) string {
	fields, ok := written.(yamlv2.MapSlice)
	if !ok {
		return ""
	}
	object, _ := read.(map[string]any)
	list := isList(&unstructured.Unstructured{Object: object})

	seen := map[string]bool{}
	var items any
	for _, field := range fields {
		key, _ := field.Key.(string)
		if key != "kind" && key != "metadata" && key != "items" {
			continue
		}
		if seen[key] && (key != "items" || losesItems(items, object, list)) {
			return key
		}
		seen[key] = true
		switch key {
		case "items":
			items = field.Value
		case "metadata":
			if renamed := repeatedIdentity(field.Value); renamed != "" {
				return renamed
			}
		}
	}
	if !list {
		return ""
	}
	return repeatedItemKey(items, object["items"])
}

// repeatedIdentity returns the key that metadata, as written, gives a value and
// then another, or "". An empty value is as none.
func repeatedIdentity(metadata any) string {
	fields, _ := metadata.(yamlv2.MapSlice)
	held := map[string]any{}
	for _, field := range fields {
		key, _ := field.Key.(string)
		if !slices.Contains(identityKeys, key) {
			continue
		}
		if earlier := held[key]; !isEmpty(earlier) && !reflect.DeepEqual(earlier, field.Value) {
			return "metadata." + key
		}
		held[key] = field.Value
	}
	return ""
}

func repeatedItemKey(written, read any) string {
	entries, _ := written.([]any)
	kept, _ := read.([]any)
	for i := range min(len(entries), len(kept)) {
		if key := repeatedKey(entries[i], kept[i]); key != "" {
			return key
		}
	}
	return ""
}

// losesItems reports whether an object is lost when other `items` take the place
// of earlier. object, which has the other ones, may be no list where it was one
// with earlier.
func losesItems(earlier any, object map[string]any, list bool) bool {
	return !saysNothing(asRead(earlier)) && (list || isListWith(object, earlier))
}

// isListWith reports whether object is a list to flatten with items, as written,
// in place of its own.
func isListWith(object map[string]any, items any) bool {
	other := map[string]any{}
	maps.Copy(other, object)
	other["items"] = asRead(items)
	return isList(&unstructured.Unstructured{Object: other})
}

// asRead gives the mappings of value, as written, the type that the decoder
// reads them as.
func asRead(value any) any {
	switch v := value.(type) {
	case []any:
		entries := make([]any, len(v))
		for i, entry := range v {
			entries[i] = asRead(entry)
		}
		return entries
	case yamlv2.MapSlice:
		fields := make(map[string]any, len(v))
		for _, pair := range v {
			if key, ok := pair.Key.(string); ok {
				fields[key] = asRead(pair.Value)
			}
		}
		return fields
	}
	return value
}

// holdsEntries reports whether a value of `items` can hold an object.
func holdsEntries(items any) bool {
	entries, ok := items.([]any)
	return items != nil && (!ok || len(entries) > 0)
}

// lostJSON returns what repeatedKey finds in the value that data begins with,
// which the decoder reads as JSON, as the reason that it is not all read.
func lostJSON(data []byte) string {
	var read map[string]any
	// Only an object fits a map, and no other value has keys.
	_ = json.NewDecoder(bytes.NewReader(data)).Decode(&read)

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	written, err := writtenJSON(decoder)
	if err != nil {
		return missingSeparator
	}
	if key := repeatedKey(written, read); key != "" {
		return repeats(key)
	}
	return ""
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
