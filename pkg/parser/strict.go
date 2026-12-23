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

	yamlv2 "go.yaml.in/yaml/v2"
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

// holdsLostObject drops the trailing markers, comments and directives before it
// looks for a second document, because yaml/v3 fails on a %YAML 1.2 directive
// that the decoder never reads.
func holdsLostObject(piece []byte) bool {
	if repeatsObjectKey(piece) {
		return true
	}
	lines := strings.Split(string(piece), "\n")
	for len(lines) > 0 && !holdsContent(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	decoder := yamlv3.NewDecoder(strings.NewReader(strings.Join(lines, "\n")))
	if decoder.Decode(&yamlv3.Node{}) != nil {
		return false
	}
	return !errors.Is(decoder.Decode(&yamlv3.Node{}), io.EOF)
}

// repeatsObjectKey reads the first document of piece with the parser of the
// decoder, which stops where that document ends and keeps every pair of a
// MapSlice; yaml/v3 reads on and can fail on what follows. A list or a scalar
// does not fit a MapSlice, and ParseDir reads past one: it has no keys.
func repeatsObjectKey(piece []byte) bool {
	var doc yamlv2.MapSlice
	if yamlv2.Unmarshal(piece, &doc) != nil {
		return false
	}
	seen := map[string]bool{}
	for _, item := range doc {
		key, ok := item.Key.(string)
		if !ok || key != "kind" && key != "metadata" {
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
