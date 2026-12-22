package parser

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const withheld = "a problem that is not shown, as its text may quote the input"

// The YAML and JSON libraries quote what they were reading, which may be a
// password, and these errors reach CI logs. Only what is listed here is shown of
// their text.
var (
	// plainKind matches a kind that an error may name. YAML folds an
	// over-indented line into the one above, which can put a value into a kind.
	plainKind = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,62}$`)

	// errorPosition matches the start of a decoder error: the step that failed
	// and the line or offset.
	errorPosition = regexp.MustCompile(`^(error converting YAML to JSON: )?(yaml: )?((line|json: offset) \d+: )?`)

	// safeProblems are whole problem texts that hold nothing of the input.
	safeProblems = []string{
		// go.yaml.in/yaml/v2
		"!!binary value contains invalid base64 data",
		"block sequence entries are not allowed in this context",
		"control characters are not allowed",
		"could not find expected ':'",
		"could not find expected directive name",
		"did not find URI escaped octet",
		"did not find expected '!'",
		"did not find expected ',' or ']'",
		"did not find expected ',' or '}'",
		"did not find expected '-' indicator",
		"did not find expected <document start>",
		"did not find expected <stream-start>",
		"did not find expected alphabetic or numeric character",
		"did not find expected comment or line break",
		"did not find expected digit or '.' character",
		"did not find expected hexdecimal number",
		"did not find expected key",
		"did not find expected node content",
		"did not find expected tag URI",
		"did not find expected version number",
		"did not find expected whitespace",
		"did not find expected whitespace or line break",
		"did not find the expected '>'",
		"document contains excessive aliasing",
		"exceeded max depth of 10000",
		"expected low surrogate area",
		"found a tab character that violates indentation",
		"found a tab character where an indentation space is expected",
		"found an incorrect leading UTF-8 octet",
		"found an incorrect trailing UTF-8 octet",
		"found an indentation indicator equal to 0",
		"found character that cannot start any token",
		"found duplicate %TAG directive",
		"found duplicate %YAML directive",
		"found extremely long version number",
		"found incompatible YAML document",
		"found invalid Unicode character escape code",
		"found undefined tag handle",
		"found unexpected document indicator",
		"found unexpected end of stream",
		"found unexpected non-alphabetical character",
		"found unknown directive name",
		"found unknown escape character",
		"incomplete UTF-16 character",
		"incomplete UTF-16 surrogate pair",
		"incomplete UTF-8 octet sequence",
		"invalid Unicode character",
		"invalid leading UTF-8 octet",
		"invalid length of a UTF-8 sequence",
		"invalid trailing UTF-8 octet",
		"map merge requires map or sequence of maps as the value",
		"mapping keys are not allowed in this context",
		"mapping values are not allowed in this context",
		"unexpected low surrogate area",
		// encoding/json
		"exceeded max depth",
		"missing value after object key",
		"object member name must be a string",
		"unexpected EOF",
		"unexpected end of JSON input",
	}

	// quotingProblems are problems that quote the input. text replaces the whole
	// of one that has the prefix and the suffix.
	quotingProblems = []struct{ prefix, suffix, text string }{
		{prefix: "unknown anchor '", text: "unknown anchor; quote a value that starts with `*`"},
		{prefix: "anchor '", text: "an anchor's value contains itself"},
		{prefix: "cannot decode !!", text: "cannot decode a value as its tag asks; quote a value that starts with `!`"},
		{prefix: "invalid map key: ", text: "invalid map key: a mapping or a list cannot be a key"},
		{prefix: "unsupported map key of type: ", text: "unsupported map key: a null or a date cannot be a key"},
		{prefix: "invalid Yaml document separator: ", text: "invalid Yaml document separator: only a comment may follow `---`"},
		{prefix: "json: unsupported value: ", text: "json: .nan and .inf cannot be written as JSON"},
		{prefix: "json: cannot unmarshal number ", text: "json: a number is out of range"},
		{prefix: "invalid escape sequence ", text: "invalid escape sequence in string"},
		// The rest of an invalid character error says where the character is.
		invalidCharacter("looking for beginning of value"),
		invalidCharacter("looking for beginning of object key string"),
		invalidCharacter("after object key"),
		invalidCharacter("after object key:value pair"),
		invalidCharacter("after array element"),
		invalidCharacter("in string"),
		invalidCharacter("in numeric literal"),
		{prefix: "invalid character ", text: "invalid character"},
	}
)

func invalidCharacter(where string) struct{ prefix, suffix, text string } {
	return struct{ prefix, suffix, text string }{
		prefix: "invalid character ",
		suffix: " " + where,
		text:   "invalid character " + where,
	}
}

// shownKind returns the kind of u, or general in place of one that is not to be
// quoted.
func shownKind(u *unstructured.Unstructured, general string) string {
	if kind := u.GetKind(); plainKind.MatchString(kind) {
		return kind
	}
	return general
}

// withoutInput rebuilds a decoder error from its position and from text known to
// quote nothing. The original is not wrapped, so that its text cannot be reached.
func withoutInput(err error) error {
	msg := err.Error()
	position := errorPosition.FindString(msg)
	return errors.New(position + safeProblem(msg[len(position):]))
}

func safeProblem(problem string) string {
	if slices.Contains(safeProblems, problem) {
		return problem
	}
	for _, q := range quotingProblems {
		if strings.HasPrefix(problem, q.prefix) && strings.HasSuffix(problem, q.suffix) {
			return q.text
		}
	}
	return withheld
}
