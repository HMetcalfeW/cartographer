package parser

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	yamlv3 "go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const (
	documentEnd = "..."
	// jsonSpace is what may stand between two JSON values.
	jsonSpace = " \t\r\n"
)

// checkLostObjects reports the first document that holds more than the decoder
// reads from it. The decoder keeps only the first YAML document of each piece,
// and the last of any repeated key, so a missing `---` drops an object silently.
// It takes what yamlPart says of input that the decoder has read to the end
// without an error.
func checkLostObjects(rest []byte, jsonDocs int) error {
	reader := yaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(rest)))
	for n := jsonDocs + 1; ; n++ {
		piece, err := reader.Read()
		if err != nil {
			return nil
		}
		if holdsLostObject(piece) {
			return fmt.Errorf("document %d: content would be dropped: missing `---` between objects, or repeated `kind` or `metadata` key", n)
		}
	}
}

// yamlPart returns the input that the decoder reads as YAML, and the offsets of
// the documents it reads as JSON before that. It must mirror YAMLOrJSONDecoder:
// when the first bufferBytes start with `{`, the input is read as a stream of
// JSON values, and whatever follows the last of them is read as YAML.
func yamlPart(data []byte) (rest []byte, starts []int) {
	if !yaml.IsJSONBuffer(data[:min(len(data), bufferBytes)]) {
		return data, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	var offset int64
	for {
		var value any
		if decoder.Decode(&value) != nil {
			return skipSpaceToNewline(data[offset:]), starts
		}
		starts = append(starts, len(data)-len(bytes.TrimLeft(data[offset:], jsonSpace)))
		offset = decoder.InputOffset()
	}
}

// skipSpaceToNewline drops the white space the decoder drops when it turns to
// YAML: up to and including the first newline.
func skipSpaceToNewline(data []byte) []byte {
	trimmed := bytes.TrimLeftFunc(data, unicode.IsSpace)
	if i := bytes.IndexByte(data[:len(data)-len(trimmed)], '\n'); i >= 0 {
		return data[i+1:]
	}
	return trimmed
}

// holdsLostObject drops the trailing markers, comments and directives first,
// because yaml/v3 fails on a %YAML 1.2 directive that the decoder never reads.
func holdsLostObject(piece []byte) bool {
	lines := strings.Split(string(piece), "\n")
	for len(lines) > 0 && !holdsContent(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	decoder := yamlv3.NewDecoder(strings.NewReader(strings.Join(lines, "\n")))
	var first yamlv3.Node
	if err := decoder.Decode(&first); err != nil {
		return repeatsKeyBeforeEnd(lines)
	}
	return repeatsObjectKey(&first) || !errors.Is(decoder.Decode(&yamlv3.Node{}), io.EOF)
}

// repeatsKeyBeforeEnd is repeatsObjectKey for a document that yaml/v3 cannot
// read in place: it reads on past a `...` or `%` line, so what follows one hides
// the keys before it. The document is read again without that.
func repeatsKeyBeforeEnd(lines []string) bool {
	for i, line := range lines {
		if !endsDocument(line) {
			continue
		}
		var doc yamlv3.Node
		if yamlv3.NewDecoder(strings.NewReader(strings.Join(lines[:i], "\n"))).Decode(&doc) == nil {
			return repeatsObjectKey(&doc)
		}
	}
	return false
}

// endsDocument reports whether line is a `...` marker or a directive. A `%` can
// also start a line of a quoted scalar, where the text before it does not parse.
func endsDocument(line string) bool {
	rest, marker := strings.CutPrefix(line, documentEnd)
	return strings.HasPrefix(line, "%") || marker && (rest == "" || strings.ContainsRune(jsonSpace, rune(rest[0])))
}

// repeatsObjectKey looks only at a mapping: ParseDir reads past a list or a
// scalar, whose entries are not keys.
func repeatsObjectKey(doc *yamlv3.Node) bool {
	if doc.Content[0].Kind != yamlv3.MappingNode {
		return false
	}
	seen := map[string]bool{}
	pairs := doc.Content[0].Content
	for i := 0; i < len(pairs); i += 2 {
		// An alias node's Value is its anchor's name, not the key.
		key := pairs[i].Value
		if pairs[i].Kind != yamlv3.ScalarNode || key != "kind" && key != "metadata" {
			continue
		}
		if seen[key] {
			return true
		}
		seen[key] = true
	}
	return false
}

// holdsContent reports whether line is more than a marker, comment, directive or
// blank.
func holdsContent(line string) bool {
	if strings.HasPrefix(line, "%") {
		return false
	}
	line = strings.TrimSpace(strings.TrimPrefix(line, documentEnd))
	return line != "" && !strings.HasPrefix(line, "#")
}
