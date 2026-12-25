// Package printable writes text from outside so that it is safe to show. It
// imports only the standard library, so that any package and its tests can use
// it without an import cycle.
package printable

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// PathError makes an error of the os package name its path on one line, as Text
// writes it: the path comes from outside, and a line break in it would split the
// message. It changes the fs.PathError that err is or wraps, and returns err.
func PathError(err error) error {
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		pathErr.Path = Text(pathErr.Path)
	}
	return err
}

// Text writes every rune that strconv.IsPrint rejects, and every byte that is
// not UTF-8, as its Go escape, so that a manifest cannot send control sequences
// to the terminal. It also writes the "[" of "##[", and the first ":" of text
// that starts with "::", as an escape: the GitHub runner reads the first
// anywhere in a line, and the second after spaces, as a command.
func Text(s string) string {
	var sb strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&sb, `\x%02x`, s[0])
		case strconv.IsPrint(r):
			sb.WriteString(s[:size])
		default:
			quoted := strconv.QuoteRune(r)
			sb.WriteString(quoted[1 : len(quoted)-1])
		}
		s = s[size:]
	}
	text := strings.ReplaceAll(sb.String(), "##[", `##\x5b`)
	if rest := strings.TrimLeft(text, " "); strings.HasPrefix(rest, "::") {
		text = text[:len(text)-len(rest)] + `\x3a` + rest[1:]
	}
	return text
}

// JSON writes as \u escapes the runes of an encoded JSON document that
// strconv.IsPrint rejects: of those from DEL up, encoding/json escapes only
// U+2028 and U+2029, and a terminal may obey the raw ones. It also writes the
// "[" of "##[" so, which the GitHub runner reads as a command anywhere in a
// line. The document decodes to the same text. It must be ASCII outside its
// strings, as what encoding/json writes is.
func JSON(doc string) string {
	var b strings.Builder
	for _, r := range doc {
		// Below DEL, the only unprintable runes left are the line breaks between
		// tokens.
		if r < 0x7f || strconv.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		for _, unit := range utf16.AppendRune(nil, r) {
			fmt.Fprintf(&b, `\u%04x`, unit)
		}
	}
	return strings.ReplaceAll(b.String(), "##[", `##\u005b`)
}
