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

// MayBeSame reports whether two names may be the same once every "${...}" of
// them is filled in, the same text in the same way. Where neither has one, that
// is whether they are.
func MayBeSame(a, b string) bool { return mayBeSame(a, b, pieces) }

// mayBeSame is MayBeSame with split for pieces.
func mayBeSame(a, b string, split func(string) []string) bool {
	if len(PlaceholderSpans(a)) > 0 && len(PlaceholderSpans(b)) > 0 {
		a, b = unshared(split(a), split(b))
	}
	switch x, y := len(PlaceholderSpans(a)) > 0, len(PlaceholderSpans(b)) > 0; {
	case x && y:
		return endsMayBeSame(a, b)
	case x:
		return CouldBecome(a, b)
	case y:
		return CouldBecome(b, a)
	}
	return a == b
}

// CouldBecome reports whether declared can turn into asked when each "${...}" of
// it is filled in, with any text or none. A name without one cannot.
func CouldBecome(declared, asked string) bool {
	spans := PlaceholderSpans(declared)
	if len(spans) == 0 {
		return false
	}
	rest, fits := strings.CutPrefix(asked, declared[:spans[0][0]])
	for i := 1; fits && i < len(spans); i++ {
		_, rest, fits = strings.Cut(rest, declared[spans[i-1][1]:spans[i][0]])
	}
	return fits && strings.HasSuffix(rest, declared[spans[len(spans)-1][1]:])
}

// unshared returns the names of the pieces x and y without what both begin and
// end with. That is filled in alike, so the two are the same exactly when what is
// left of them is.
func unshared(x, y []string) (string, string) {
	for len(x) > 0 && len(y) > 0 && x[0] == y[0] {
		x, y = x[1:], y[1:]
	}
	for len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1] {
		x, y = x[:len(x)-1], y[:len(y)-1]
	}
	return strings.Join(x, ""), strings.Join(y, "")
}

// pieces splits s into its bytes, keeping each "${...}" whole.
func pieces(s string) []string {
	var found []string
	at := 0
	for _, span := range append(PlaceholderSpans(s), [2]int{len(s), len(s)}) {
		for ; at < span[0]; at++ {
			found = append(found, s[at:at+1])
		}
		if at < span[1] {
			found = append(found, s[at:span[1]])
		}
		at = span[1]
	}
	return found
}

// endsMayBeSame reports whether two names that each have a "${...}" may be the
// same. What either has between two of them, one of the other can take.
func endsMayBeSame(a, b string) bool {
	ends := func(s string) (head, tail string) {
		spans := PlaceholderSpans(s)
		return s[:spans[0][0]], s[spans[len(spans)-1][1]:]
	}
	headA, tailA := ends(a)
	headB, tailB := ends(b)
	return (strings.HasPrefix(headA, headB) || strings.HasPrefix(headB, headA)) &&
		(strings.HasSuffix(tailA, tailB) || strings.HasSuffix(tailB, tailA))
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

// standIns collects the words that stand in the values of one selector. literal
// keeps each value as it is, as a cluster holds it.
type standIns struct {
	literal bool
	words   []string
}

func (w *standIns) of(value string) string {
	if w.literal {
		return value
	}
	plain, words := standIn(value)
	w.words = append(w.words, words...)
	return plain
}

// selector makes s, built of stand-ins, read as the input wrote it, and err too.
func (w standIns) selector(s labels.Selector, err error) (labels.Selector, error) {
	if len(w.words) == 0 {
		return s, err
	}
	written := strings.NewReplacer(w.words...)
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

// writtenValues returns what gives a value of selector as the input wrote it.
func writtenValues(selector labels.Selector) func(string) string {
	if s, ok := selector.(writtenSelector); ok {
		return s.written.Replace
	}
	return func(value string) string { return value }
}

// MatchFilled matches selector, from PodSelector, with the labels of set once
// every "${...}" of the two is filled in. same says whether a value of the
// selector and one of a label may then be the same. may is false when no filling
// in makes selector match, and surely when some makes it not.
func MatchFilled(selector labels.Selector, set labels.Set, same func(asked, has string) bool) (may, surely bool) {
	written := writtenValues(selector)
	// A selector that is not selectable matches nothing, whatever fills it in.
	requirements, selectable := selector.Requirements()
	// Nearly every selector and pod differ in a label that nothing fills in.
	// Those are told apart first, because the rest costs far more.
	for i := range requirements {
		if rulesOut(&requirements[i], set, written) {
			return false, false
		}
	}
	may, surely = selectable, selectable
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

// rulesOut reports whether r does not match set, and no filling in can make it.
func rulesOut(r *labels.Requirement, set labels.Set, written func(string) string) bool {
	value, ok := set[r.Key()]
	if strings.Contains(value, "${") || r.Matches(set) {
		return false
	}
	// A label that is not there stays so, whatever the values that r names.
	return !ok || !slices.ContainsFunc(r.ValuesUnsorted(), func(asked string) bool {
		return strings.Contains(written(asked), "${")
	})
}
