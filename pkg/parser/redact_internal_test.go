package parser

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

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
