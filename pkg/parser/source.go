package parser

import (
	"bytes"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

var (
	newline        = []byte("\n")
	documentMarker = []byte("---")
	byteOrderMark  = []byte("\ufeff")
	// sourceComment is how Helm names the template of a document.
	sourceComment = []byte("# Source: ")
)

// Source is where an object is declared.
type Source struct {
	// File is the file as ParseDir or ParseFile names it, and empty for
	// ParseYAML.
	File string
	// Line, counted from 1, is where the object's document begins, leaving out
	// blank, comment, directive and `---` lines. Items of a List have the line of
	// the list, and a document read as JSON the line where its value begins.
	Line int
	// Template is the text of the `# Source:` comment before that line, or empty.
	Template string
}

// Sources holds the source of each object. It is keyed by pointer, as two
// objects can be equal and still be declared in two places.
type Sources map[*unstructured.Unstructured]Source

// span is the objects that one document added: those before end that are not in
// an earlier span.
type span struct{ document, end int }

// sourcesOf gives each of objs the position of its document. spans are in the
// order of the documents.
func sourcesOf(objs []*unstructured.Unstructured, spans []span, at *locator, file string) Sources {
	sources := make(Sources, len(objs))
	start := 0
	for _, s := range spans {
		source := at.locate(s.document)
		source.File = file
		for _, obj := range objs[start:s.end] {
			sources[obj] = source
		}
		start = s.end
	}
	return sources
}

// locator finds where the documents of an input begin. It is asked for them by
// the numbers of parseDocuments, in rising order, so that it reads the input
// once and never counts objects itself.
type locator struct {
	data []byte
	// starts holds the offsets of the documents that are read as JSON.
	starts []int
	// jsonLine is the line of data[offset].
	offset, jsonLine int
	// rest is the YAML that is not read yet, line its first line and next the
	// number of the document that it begins with.
	rest       []byte
	line, next int
}

// newLocator takes what yamlPart says of data.
func newLocator(data, rest []byte, starts []int) *locator {
	return &locator{
		data:     data,
		starts:   starts,
		jsonLine: 1,
		rest:     rest,
		line:     1 + bytes.Count(data[:len(data)-len(rest)], newline),
		next:     len(starts) + 1,
	}
}

func (l *locator) locate(document int) Source {
	if document <= len(l.starts) {
		start := l.starts[document-1]
		l.jsonLine += bytes.Count(l.data[l.offset:start], newline)
		l.offset = start
		return Source{Line: l.jsonLine}
	}
	for ; l.next < document; l.next++ {
		l.piece()
	}
	l.next++
	return l.piece()
}

// piece reads the next document of the YAML as yaml.YAMLReader splits it: a
// line that starts with `---` ends it, unless no line comes before that one.
func (l *locator) piece() Source {
	var source Source
	for first := true; len(l.rest) > 0; first = false {
		line, rest, _ := bytes.Cut(l.rest, newline)
		l.rest = rest
		l.line++
		if !first && bytes.HasPrefix(line, documentMarker) {
			break
		}
		if source.Line == 0 {
			source.read(line, l.line-1)
		}
	}
	return source
}

// read takes what a line that is not past the start of a document says of it.
func (s *Source) read(line []byte, number int) {
	text := bytes.TrimPrefix(line, byteOrderMark)
	if template, ok := bytes.CutPrefix(bytes.TrimSpace(text), sourceComment); ok {
		s.Template = string(template)
		return
	}
	if !bytes.HasPrefix(text, documentMarker) && holdsContent(string(text)) {
		s.Line = number
	}
}
