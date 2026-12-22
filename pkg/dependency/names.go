package dependency

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// displayNames returns how DOT, Mermaid and the tree write each node. A
// namespace that all the namespaced nodes share says nothing, so it is left out
// then.
func displayNames(nodes []Node) map[Ref]string {
	namespaces := make(map[string]bool)
	for _, n := range nodes {
		if n.Namespace != "" {
			namespaces[n.Namespace] = true
		}
	}

	names := make(map[Ref]string, len(nodes))
	for _, n := range nodes {
		shown := n.Ref
		if len(namespaces) == 1 {
			shown.Namespace = ""
		}
		names[n.Ref] = shown.ID()
	}
	return names
}

// PrintableText writes every rune that strconv.IsPrint rejects, and every byte
// that is not UTF-8, as its Go escape, so that a manifest cannot send control
// sequences to the terminal.
func PrintableText(s string) string {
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
	return sb.String()
}
