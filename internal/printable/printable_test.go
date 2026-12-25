package printable_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/internal/printable"
)

func TestPathError(t *testing.T) {
	tests := []struct {
		name, path, want string
	}{
		{name: "unprintable path", path: "a\nb\x1b", want: `open a\nb\x1b: file does not exist`},
		{name: "quote and backslash stay", path: "a\n\"b\" \\c", want: `open a\n"b" \c: file does not exist`},
		{name: "printable path", path: `a "b" \c é`, want: `open a "b" \c é: file does not exist`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := printable.PathError(&fs.PathError{Op: "open", Path: tt.path, Err: fs.ErrNotExist})

			require.EqualError(t, err, tt.want)
			assert.ErrorIs(t, err, fs.ErrNotExist)
		})
	}

	t.Run("any other error is left as it is", func(t *testing.T) {
		other := errors.New("a\nb")

		assert.Same(t, other, printable.PathError(other))
		assert.NoError(t, printable.PathError(nil))
	})
}

func TestText(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"an ID", "shop/ClusterRole/system:node-*", "shop/ClusterRole/system:node-*"},
		{"other scripts", "größe 東京", "größe 東京"},
		{"line breaks", "a\nb\r\tc", `a\nb\r\tc`},
		{"ANSI sequence", "\x1b[31mred", `\x1b[31mred`},
		{"C1 control", "\u009b2K", `\u009b2K`},
		{"text direction", "a\u202eb", `a\u202eb`},
		{"not UTF-8", "a\xffb", `a\xffb`},
		{"old runner command", "##[error]x", `##\x5berror]x`},
		{"old runner command inside text", "a ##[add-mask]b", `a ##\x5badd-mask]b`},
		{"more hashes", "###[[x", `###\x5b[x`},
		{"two old runner commands", "##[##[", `##\x5b##\x5b`},
		{"runner command", "::error::x", `\x3a:error::x`},
		{"runner command after spaces", "  ::error::x", `  \x3a:error::x`},
		{"more colons", ":::", `\x3a::`},
		{"both", "::x ##[y]", `\x3a:x ##\x5by]`},
		{"one hash", "#[x] # [y]", "#[x] # [y]"},
		{"hashes apart from the bracket", "## [x]", "## [x]"},
		{"colons inside text", "a::b ::", "a::b ::"},
		{"one colon", ":a", ":a"},
		{"a tab before colons", "\t::x", `\t::x`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, printable.Text(tt.in))
			// Text that is escaped twice, as in an error that quotes a name, stays.
			assert.Equal(t, tt.want, printable.Text(tt.want))
		})
	}
}

func TestJSON(t *testing.T) {
	const printableRunes = "\u00e9 \u65e5\u672c \U0001f600"
	tests := []struct {
		name, text, written string
	}{
		{name: "DEL", text: "\x7f", written: `\u007f`},
		{name: "C1 control", text: "\u0085", written: `\u0085`},
		{name: "C1 control sequence introducer", text: "\u009b", written: `\u009b`},
		{name: "no-break space", text: "\u00a0", written: `\u00a0`},
		{name: "bidi override", text: "\u202e", written: `\u202e`},
		{name: "line separator", text: "\u2028", written: `\u2028`},
		{name: "private use", text: "\ue000", written: `\ue000`},
		{name: "above U+FFFF", text: "\U000e0001", written: `\udb40\udc01`},
		{name: "C0 control", text: "\x1b", written: `\u001b`},
		{name: "printable non-ASCII", text: printableRunes, written: printableRunes},
		{name: "replacement character", text: "\ufffd", written: "\ufffd"},
		{name: "old runner command", text: "##[error]x", written: `##\u005berror]x`},
		{name: "more hashes", text: "###[[##[", written: `###\u005b[##\u005b`},
		{name: "one hash", text: "#[x] ## [y]", written: "#[x] ## [y]"},
		// A line of JSON cannot start with "::", so the colons stay.
		{name: "runner command", text: "::error::x", written: "::error::x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := json.Marshal([]string{tt.text})
			require.NoError(t, err)

			out := printable.JSON(string(data))

			assert.Equal(t, `["`+tt.written+`"]`, out)
			var got []string
			require.NoError(t, json.Unmarshal([]byte(out), &got))
			assert.Equal(t, []string{tt.text}, got)
		})
	}

	t.Run("line breaks between tokens stay", func(t *testing.T) {
		const doc = "{\n  \"a\": 1\n}\n"

		assert.Equal(t, doc, printable.JSON(doc))
	})
}
