package parser

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestParseYAML_EverySafeProblemIsShown(t *testing.T) {
	const (
		// The decoder keeps to JSON after two JSON values.
		twoObjects = `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"a"}}
{"apiVersion":"v1","kind":"Secret","metadata":{"name":"b"}}
`
		utf16 = "\xff\xfea\x00:\x00 \x00"
		// One past the limit of both libraries.
		tooDeep = 10001
	)
	// Each anchor is ten of the one before.
	aliases := "a: &a [x,x,x,x,x,x,x,x,x,x]\n"
	for _, name := range []string{"b", "c", "d"} {
		previous := "*" + string(name[0]-1)
		aliases += name + ": &" + name + " [" + strings.Repeat(previous+",", 9) + previous + "]\n"
	}

	tests := []struct {
		problem string
		input   string
	}{
		{problem: "!!binary value contains invalid base64 data", input: "a: !!binary x!\n"},
		{problem: "block sequence entries are not allowed in this context", input: "a: - b\n"},
		{problem: "control characters are not allowed", input: "a: \x01\n"},
		{problem: "could not find expected ':'", input: "a: 1\nb\n"},
		{problem: "could not find expected directive name", input: "%\n---\n"},
		{problem: "did not find URI escaped octet", input: "a: !<%zz> x\n"},
		{problem: "did not find expected '!'", input: "%TAG a b\n---\n"},
		{problem: "did not find expected ',' or ']'", input: "a: [b\n"},
		{problem: "did not find expected ',' or '}'", input: "a: {b\n"},
		{problem: "did not find expected '-' indicator", input: "- a\nb: 1\n"},
		{problem: "did not find expected <document start>", input: "%YAML 1.1\na: b\n"},
		{problem: "did not find expected alphabetic or numeric character", input: "a: & x\n"},
		{problem: "did not find expected comment or line break", input: "a: | x\n  b\n"},
		{problem: "did not find expected digit or '.' character", input: "%YAML 1x\n---\n"},
		{problem: "did not find expected hexdecimal number", input: `a: "\xzz"`},
		{problem: "did not find expected key", input: `a: "b" c`},
		{problem: "did not find expected node content", input: "a: ]\n"},
		{problem: "did not find expected tag URI", input: "a: !<> x\n"},
		{problem: "did not find expected version number", input: "%YAML x\n---\n"},
		{problem: "did not find expected whitespace", input: "%TAG !a!x y\n---\n"},
		{problem: "did not find expected whitespace or line break", input: "a: !<a>b x\n"},
		{problem: "did not find the expected '>'", input: "a: !<b x\n"},
		{problem: "document contains excessive aliasing", input: aliases},
		{problem: "exceeded max depth of 10000", input: "a: " + strings.Repeat("[", tooDeep)},
		{problem: "expected low surrogate area", input: utf16 + "\x00\xd8a\x00"},
		{problem: "found a tab character that violates indentation", input: "a: b\n\tc\n"},
		{problem: "found a tab character where an indentation space is expected", input: "a: |\n\tb\n"},
		{problem: "found an incorrect leading UTF-8 octet", input: "a: !%ff x\n"},
		{problem: "found an incorrect trailing UTF-8 octet", input: "a: !%c3%41 x\n"},
		{problem: "found an indentation indicator equal to 0", input: "a: |0\n"},
		{problem: "found character that cannot start any token", input: "a: @b\n"},
		{problem: "found duplicate %TAG directive", input: "%TAG !a! x\n%TAG !a! y\n---\n"},
		{problem: "found duplicate %YAML directive", input: "%YAML 1.1\n%YAML 1.1\n---\n"},
		{problem: "found extremely long version number", input: "%YAML 1111111111.1\n---\n"},
		{problem: "found incompatible YAML document", input: "%YAML 2.0\n---\n"},
		{problem: "found invalid Unicode character escape code", input: `a: "\ud800"`},
		{problem: "found undefined tag handle", input: "a: !x!y z\n"},
		{problem: "found unexpected document indicator", input: "a: \"b\n... \n"},
		{problem: "found unexpected end of stream", input: `a: "b`},
		{problem: "found unexpected non-alphabetical character", input: "%YAML@ 1.1\n---\n"},
		{problem: "found unknown directive name", input: "%FOO bar\n---\n"},
		{problem: "found unknown escape character", input: `a: "\q"`},
		{problem: "incomplete UTF-16 character", input: "\xff\xfe"},
		{problem: "incomplete UTF-16 surrogate pair", input: utf16 + "\x00\xd8"},
		{problem: "incomplete UTF-8 octet sequence", input: "a: \xf0"},
		{problem: "invalid Unicode character", input: "a: \xed\xa0\x80\n"},
		{problem: "invalid leading UTF-8 octet", input: "a: \xff\n"},
		{problem: "invalid length of a UTF-8 sequence", input: "a: \xc0\xaf\n"},
		{problem: "invalid trailing UTF-8 octet", input: "a: \xc3a\n"},
		{problem: "map merge requires map or sequence of maps as the value", input: "a:\n  <<: 1\n"},
		{problem: "mapping keys are not allowed in this context", input: "a: ? b\n"},
		{problem: "mapping values are not allowed in this context", input: "a: b: c\n"},
		{problem: "unexpected low surrogate area", input: utf16 + "\x00\xdc\n\x00"},
		{problem: "exceeded max depth", input: twoObjects + `{"a":` + strings.Repeat("[", tooDeep)},
		{problem: "unexpected EOF", input: twoObjects + `{"a":`},
	}

	var tested []string
	for _, tt := range tests {
		tested = append(tested, tt.problem)
		t.Run(tt.problem, func(t *testing.T) {
			_, _, err := ParseYAML([]byte(tt.input))
			require.Error(t, err)

			_, msg, _ := strings.Cut(err.Error(), ": ")
			problem := msg[len(errorPosition.FindString(msg)):]
			assert.Equal(t, tt.problem, strings.TrimSuffix(problem, versionHint))
		})
	}
	assert.ElementsMatch(t, safeProblems, tested, "every listed problem needs an input here")
}

// No input reaches these: they stand for texts that a new library version adds.
func TestWithoutInput_UnlistedProblemIsNotShown(t *testing.T) {
	tests := []struct {
		name string
		msg  string
		want string
	}{
		{
			name: "new problem with a line",
			msg:  "error converting YAML to JSON: yaml: line 3: bad thing hunter2",
			want: "error converting YAML to JSON: yaml: line 3: " + withheld,
		},
		{
			name: "new problem with an offset",
			msg:  "json: offset 7: bad thing hunter2",
			want: "json: offset 7: " + withheld,
		},
		{name: "new error without a position", msg: "hunter2: line 3: bad thing", want: withheld},
		{
			name: "a listed problem with more after it",
			msg:  "yaml: line 3: did not find expected key: hunter2",
			want: "yaml: line 3: " + withheld,
		},
		{
			name: "type errors",
			msg:  "yaml: unmarshal errors:\n  line 2: cannot unmarshal !!str `hunter2` into int",
			want: "yaml: " + withheld,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.EqualError(t, withoutInput(errors.New(tt.msg)), tt.want)
		})
	}
}

func TestShownKind(t *testing.T) {
	longest := "K" + strings.Repeat("a", 62)

	tests := []struct {
		name  string
		kind  string
		shown bool
	}{
		{name: "a word", kind: "ConfigMap", shown: true},
		{name: "a word with a digit", kind: "S3Bucket", shown: true},
		{name: "63 characters", kind: longest, shown: true},
		{name: "64 characters", kind: longest + "a"},
		{name: "empty", kind: ""},
		{name: "a space", kind: "Secret hunter2"},
		{name: "punctuation", kind: "hunter-2!x"},
		{name: "a digit first", kind: "2hunter"},
		{name: "not ASCII", kind: "Secr\u00e9t"},
		{name: "a trailing newline", kind: "Secret\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := "the object"
			if tt.shown {
				want = tt.kind
			}
			u := &unstructured.Unstructured{Object: map[string]any{"kind": tt.kind}}

			assert.Equal(t, want, shownKind(u, "the object"))
		})
	}
}
