package check

import "strings"

// placeholderSpans returns where each "${...}" of s starts and ends. Braces may
// nest in one, and one that is not closed takes the rest of s.
func placeholderSpans(s string) [][2]int {
	var spans [][2]int
	for at := 0; ; {
		start := strings.Index(s[at:], "${")
		if start < 0 {
			return spans
		}
		start += at
		end := start + len("${")
		for depth := 1; end < len(s) && depth > 0; end++ {
			switch s[end] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		spans = append(spans, [2]int{start, end})
		at = end
	}
}

// couldBecome reports whether declared can turn into asked when each "${...}" of
// it is filled in, with any text or none. A name without one cannot.
func couldBecome(declared, asked string) bool {
	spans := placeholderSpans(declared)
	if len(spans) == 0 {
		return false
	}
	rest, fits := strings.CutPrefix(asked, declared[:spans[0][0]])
	for i := 1; fits && i < len(spans); i++ {
		_, rest, fits = strings.Cut(rest, declared[spans[i-1][1]:spans[i][0]])
	}
	return fits && strings.HasSuffix(rest, declared[spans[len(spans)-1][1]:])
}

// maskPlaceholders returns s with each "${...}" written over, byte for byte, so
// that nothing inside one is taken for a separator.
func maskPlaceholders(s string) string {
	masked := []byte(s)
	for _, span := range placeholderSpans(s) {
		for i := span[0]; i < span[1]; i++ {
			masked[i] = '_'
		}
	}
	return string(masked)
}
