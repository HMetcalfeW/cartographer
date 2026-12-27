package dependency

import (
	"errors"
	"fmt"
	"hash/crc32"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/validate/content"
	"k8s.io/apimachinery/pkg/labels"
)

// PlaceholderSpans returns where each "${...}" of s, which is filled in before a
// cluster sees it, starts and ends. Braces may nest in one, and one that is not
// closed takes the rest of s.
func PlaceholderSpans(s string) [][2]int {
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

// standIn writes each "${...}" of a label value as a plain word, the same one for
// the same text, so that apimachinery takes the value and compares it as it is
// written. words holds each word and what it stands for. A value that is invalid
// beside its "${...}" is left as it is, to be rejected.
func standIn(value string) (plain string, words []string) {
	spans := PlaceholderSpans(value)
	if len(spans) == 0 {
		return value, nil
	}
	var written, shape strings.Builder
	at := 0
	for _, span := range spans {
		word := wordFor(value[span[0]:span[1]])
		words = append(words, word, value[span[0]:span[1]])
		written.WriteString(value[at:span[0]] + word)
		shape.WriteString(value[at:span[0]] + "x")
		at = span[1]
	}
	written.WriteString(value[at:])
	shape.WriteString(value[at:])
	if len(content.IsLabelValue(shape.String())) > 0 {
		return value, nil
	}
	// Words are longer than some of what they stand for.
	if written.Len() > content.LabelValueMaxLength {
		word := wordFor(value)
		return word, []string{word, value}
	}
	return written.String(), words
}

func wordFor(s string) string { return fmt.Sprintf("zz%08x", crc32.ChecksumIEEE([]byte(s))) }

// standInLabels writes the values of set, which a selector may be compared with,
// as standIn does.
func standInLabels(set labels.Set) {
	for key, value := range set {
		set[key], _ = standIn(value)
	}
}

// standIns collects the words that stand in the values of one selector.
type standIns []string

func (w *standIns) of(value string) string {
	plain, words := standIn(value)
	*w = append(*w, words...)
	return plain
}

// selector makes s, built of stand-ins, read as the input wrote it, and err too.
func (w standIns) selector(s labels.Selector, err error) (labels.Selector, error) {
	if len(w) == 0 {
		return s, err
	}
	written := strings.NewReplacer(w...)
	if err != nil {
		return nil, errors.New(written.Replace(err.Error()))
	}
	return writtenSelector{Selector: s, written: written}, nil
}

// writtenSelector matches labels that have stand-ins too, and its text is what
// the input wrote.
type writtenSelector struct {
	labels.Selector
	written *strings.Replacer
}

func (s writtenSelector) String() string { return s.written.Replace(s.Selector.String()) }

// MatchFilled matches selector, from PodSelector or MonitorSelector, with the
// labels of set once every "${...}" of the two is filled in. same says whether a
// value of the selector and one of a label may then be the same. may is false
// when no filling in makes selector match, and surely when some makes it not.
func MatchFilled(selector labels.Selector, set labels.Set, same func(asked, has string) bool) (may, surely bool) {
	written := func(value string) string { return value }
	if s, ok := selector.(writtenSelector); ok {
		written = s.written.Replace
	}
	may, surely = true, true
	requirements, _ := selector.Requirements()
	for _, r := range requirements {
		value, ok := set[r.Key()]
		plain, _ := standIn(value)
		is := labels.Set{}
		if ok {
			is[r.Key()] = plain
		}
		holds := r.Matches(is)
		// Filled in, the label may be one of the values that the requirement names.
		turns := ok && slices.ContainsFunc(r.ValuesUnsorted(), func(asked string) bool {
			return same(written(asked), value) && r.Matches(labels.Set{r.Key(): asked}) != holds
		})
		may = may && (holds || turns)
		surely = surely && holds && !turns
	}
	return may, surely
}
