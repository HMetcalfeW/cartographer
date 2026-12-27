package parser

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	yamlv2 "go.yaml.in/yaml/v2"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const (
	documentEnd = "..."
	// jsonSpace is what may stand between two JSON values.
	jsonSpace = " \t\r\n"
	// yamlBlank is what YAML takes for white space within a line.
	yamlBlank = " \t"

	versionHint = ": only YAML 1.1 is read; remove the `%YAML` directive"

	missingSeparator = "is a `---` missing between objects, or on a line that does not end in a newline?"
)

var (
	percent = []byte("%")
	// directive matches a whole `%YAML` or `%TAG` line. Anything else that
	// starts with `%` is text, which may hold an object.
	directive = regexp.MustCompile(`^%(YAML[ \t]+[0-9]+\.[0-9]+|TAG[ \t]+![0-9A-Za-z_-]*!?[ \t]+[0-9A-Za-z;/?:@&=+$,._~*'()\[\]%!#-]+)([ \t]+(#.*)?)?$`)
	// version11 matches the directive for the version that the decoder reads.
	version11 = regexp.MustCompile(`^%YAML[ \t]+1\.1([ \t]+(#.*)?)?$`)
	// trailingComment matches a comment on a line with no quote to hold the `#`.
	trailingComment = regexp.MustCompile(`[ \t]#.*`)
)

// commentPreludes turns into comments the `%YAML 1.1` directives of data that
// stand alone before a `---`. The decoder splits at every `---`, so it gets the
// directive that opens a document without that document, which yaml/v2 refuses,
// though 1.1 is what it reads anyway. No line or offset moves. A repeated
// directive is invalid and stays, for yaml/v2 to refuse.
func commentPreludes(data []byte) []byte {
	out := bytes.Clone(data)
	var versions [][]byte
	first, content := true, false
	for line := range bytes.SplitSeq(out, newline) {
		if !first && bytes.HasPrefix(line, documentMarker) {
			if !content && len(versions) == 1 {
				versions[0][bytes.IndexByte(versions[0], '%')] = '#'
			}
			versions, first, content = nil, true, false
			continue
		}
		first = false
		for _, part := range yamlLines(line) {
			content = content || holdsText(part)
			if version11.Match(bytes.TrimRightFunc(bytes.TrimPrefix(part, byteOrderMark), isBreak)) {
				versions = append(versions, part)
			}
		}
	}
	return out
}

// explain adds to a decoder error what to change, where the error does not say.
func explain(err error) error {
	if strings.HasSuffix(err.Error(), "found incompatible YAML document") {
		return fmt.Errorf("%w%s", err, versionHint)
	}
	return err
}

// checkLostObjects reports the first document that holds more than the decoder
// reads from it. The decoder keeps only the first YAML document of each piece,
// and the last of any repeated key, so a missing `---` drops an object silently.
// It takes data that the decoder has read to the end without an error, and what
// yamlPart says of it.
func checkLostObjects(data, rest []byte, starts []int) error {
	for i, start := range starts {
		if reason := lostJSON(data[start:]); reason != "" {
			return lostObject(i+1, reason)
		}
	}
	reader := yaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(rest)))
	for n := len(starts) + 1; ; n++ {
		piece, err := reader.Read()
		if err != nil {
			break
		}
		if reason := lostInPiece(piece); reason != "" {
			return lostObject(n, reason)
		}
	}
	if n, lost := droppedBySeparator(rest); lost {
		return lostObject(len(starts)+n, missingSeparator)
	}
	return nil
}

func lostObject(document int, reason string) error {
	return fmt.Errorf("document %d: content would be dropped: %s", document, reason)
}

// repeats and replaces are the reasons that name a key of a fixed set, and no
// value.
func repeats(key string) string {
	return "the key `" + key + "` is repeated, as when two objects are run together"
}

func replaces(key string) string {
	return "a `<<` replaces the value of `" + key + "`"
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

// lostInPiece returns why the decoder, which reads the first document of piece,
// leaves something of piece unread, or "".
func lostInPiece(piece []byte) string {
	// A piece without text has nothing to lose, though yaml may fail on it: on a
	// tab, which may follow a JSON value.
	if isBlank(piece) {
		return ""
	}
	// The keys are those of piece as it is, which is what the decoder reads.
	written, _ := readFirst(piece)
	var read map[string]any
	// A list or a scalar does not fit a map. ParseDir reads past one: it has no
	// keys.
	_ = yaml.Unmarshal(piece, &read)
	if key := repeatedKey(written, read); key != "" {
		return repeats(key)
	}
	if key := replacedByMerge(piece, read); key != "" {
		return replaces(key)
	}
	if hidesDirective(written) || !isOneDocument(piece) && !onlyStrayText(piece) {
		return missingSeparator
	}
	return ""
}

// isOneDocument reports whether piece holds one document and, at most, what says
// nothing after it.
func isOneDocument(piece []byte) bool {
	if _, alone := readFirst(piece); alone {
		return true
	}
	_, alone := readFirst(commentTrailingDirectives(piece))
	return alone
}

// readFirst reads the first document of piece with the parser of the decoder,
// keeping every pair of a mapping, and reports whether nothing follows it.
func readFirst(piece []byte) (first yamlv2.MapSlice, alone bool) {
	decoder := yamlv2.NewDecoder(bytes.NewReader(piece))
	var mismatch *yamlv2.TypeError
	switch err := decoder.Decode(&first); {
	case errors.Is(err, io.EOF):
		return nil, true
	case err != nil && !errors.As(err, &mismatch):
		return nil, false
	}
	var next any
	return first, errors.Is(decoder.Decode(&next), io.EOF)
}

// hidesDirective reports whether a key of document is a directive behind a byte
// order mark, as joined files give. YAML reads that line as a key, so the object
// after it becomes a value of the object before it.
func hidesDirective(document yamlv2.MapSlice) bool {
	for _, field := range document {
		key, _ := field.Key.(string)
		if line, ok := bytes.CutPrefix([]byte(key), byteOrderMark); ok && bytes.HasPrefix(line, percent) {
			return true
		}
	}
	return false
}

// commentTrailingDirectives turns the directives that no content follows into
// comments: the decoder reads none of them, and yaml/v2 fails on one that is not
// %YAML 1.1 with a `---` after it. Such a line can also stand in a quoted scalar,
// which stays whole when only the `%` changes.
func commentTrailingDirectives(piece []byte) []byte {
	out := bytes.Clone(piece)
	lines := yamlLines(out)
	for i := len(lines) - 1; i >= 0 && !holdsText(lines[i]); i-- {
		if isDirective(lines[i]) {
			lines[i][0] = '#'
		}
	}
	return out
}

// onlyStrayText reports whether nothing that can be content follows the first
// document of piece. That document ends before a directive, or at the first
// `...`, which no document holds. A directive's line can also be part of a quoted
// scalar, so of those only the last is tried.
func onlyStrayText(piece []byte) bool {
	offset, directiveStart, directiveEnd := 0, 0, 0
	for _, line := range yamlLines(piece) {
		if _, marker := afterMarker(bytes.TrimRightFunc(line, isBreak)); marker {
			end := offset + len(documentEnd)
			if endsFirstDocument(piece, end, end) {
				return true
			}
			break
		}
		if isDirective(line) {
			directiveStart, directiveEnd = offset, offset+len(line)
		}
		offset += len(line)
	}
	return directiveEnd > 0 && endsFirstDocument(piece, directiveStart, directiveEnd)
}

// endsFirstDocument reports whether piece[:end] is one document and
// piece[after:] is nothing but what may follow it.
func endsFirstDocument(piece []byte, end, after int) bool {
	return isStray(piece, piece[after:]) && isOneDocument(piece[:end])
}

// isStray reports whether text, which follows the first document of piece, holds
// no content: it is comments and the like, or stray characters. Those are text
// without a `:`, which an object cannot be written without, that stops yaml/v3
// while it still reads the first document. Where yaml/v3 gets past that, what
// follows is YAML, and dropping it would lose it.
func isStray(piece, text []byte) bool {
	if !slices.ContainsFunc(yamlLines(text), func(line []byte) bool { return holdsText(line) && !isBareStart(line) }) {
		return true
	}
	if mayHoldPair(text) {
		return false
	}
	_, err := parseRoot(piece)
	return err != nil
}

// isBareStart reports whether line only starts a document, as a `---` does that
// the decoder does not split at: behind a byte order mark or a CR.
func isBareStart(line []byte) bool {
	rest, ok := bytes.CutPrefix(bytes.TrimPrefix(line, byteOrderMark), documentMarker)
	rest = bytes.TrimRightFunc(rest, isBreak)
	return ok && (len(rest) == 0 || bytes.ContainsRune([]byte(yamlBlank), rune(rest[0])) && !holdsContent(rest))
}

// mayHoldPair reports whether a line of text has a `:` outside its comment, as
// each key of an object with its value does. Comment and directive lines have no
// key.
func mayHoldPair(text []byte) bool {
	return slices.ContainsFunc(yamlLines(text), func(line []byte) bool {
		if !bytes.ContainsAny(line, `"'`) {
			line = trailingComment.ReplaceAll(line, nil)
		}
		return holdsText(line) && bytes.ContainsRune(line, ':')
	})
}

// isBlank reports whether no line of text holds more than a marker, comment,
// directive or blank.
func isBlank(text []byte) bool {
	return !slices.ContainsFunc(yamlLines(text), holdsText)
}

// droppedBySeparator looks for a `---` line that takes an object with it. The
// decoder splits only at "\n" and drops the whole line that ends a document, so
// what follows a CR, NEL, LS or PS after its comment is never read. n counts the
// documents of rest from 1.
func droppedBySeparator(rest []byte) (n int, lost bool) {
	n, first := 1, true
	for line := range bytes.SplitSeq(rest, newline) {
		if first || !bytes.HasPrefix(line, documentMarker) {
			first = false
			continue
		}
		if mayHoldPair(line[len(yamlLines(line)[0]):]) {
			return n, true
		}
		n, first = n+1, true
	}
	return 0, false
}

// yamlLines splits data at every break that YAML knows, and keeps the breaks.
// The lines share the memory of data.
func yamlLines(data []byte) [][]byte {
	var lines [][]byte
	for len(data) > 0 {
		end := bytes.IndexFunc(data, isBreak)
		if end < 0 {
			return append(lines, data)
		}
		_, size := utf8.DecodeRune(data[end:])
		lines = append(lines, data[:end+size])
		data = data[end+size:]
	}
	return lines
}

func isBreak(r rune) bool {
	switch r {
	case '\n', '\r', '\u0085', '\u2028', '\u2029':
		return true
	}
	return false
}

func isDirective(line []byte) bool {
	return directive.Match(bytes.TrimRightFunc(line, isBreak))
}

// holdsText is holdsContent for a line that may start with a byte order mark.
func holdsText(line []byte) bool {
	return holdsContent(bytes.TrimPrefix(line, byteOrderMark))
}

// holdsContent reports whether line is more than a marker, comment, directive or
// blank.
func holdsContent(line []byte) bool {
	line = bytes.TrimRightFunc(line, isBreak)
	if isDirective(line) {
		return false
	}
	if rest, ok := afterMarker(line); ok {
		line = rest
	}
	line = bytes.TrimLeft(line, yamlBlank)
	return len(line) > 0 && line[0] != '#'
}

// afterMarker returns what follows the `...` that line starts with. Dots that
// run into other text are not a marker.
func afterMarker(line []byte) (rest []byte, ok bool) {
	rest, ok = bytes.CutPrefix(line, []byte(documentEnd))
	if !ok || len(rest) > 0 && !bytes.ContainsRune([]byte(yamlBlank), rune(rest[0])) {
		return nil, false
	}
	return rest, true
}
