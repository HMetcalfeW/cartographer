package check

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	schemaVersion = 1
	// stdinName is what Text calls a source without a file name.
	stdinName = "stdin"
)

type document struct {
	SchemaVersion int              `json:"schemaVersion"`
	Findings      []locatedFinding `json:"findings"`
	Skipped       []locatedSkip    `json:"skipped"`
}

// location is a parser.Source as JSON writes it.
type location struct {
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Template string `json:"template,omitempty"`
}

type locatedFinding struct {
	Finding
	location
}

type locatedSkip struct {
	Skip
	location
}

// location returns where from is declared, and nothing at all when the line is
// not known.
func (r Report) location(from string) location {
	source := r.Sources[from]
	if source.Line == 0 {
		return location{}
	}
	return location(source)
}

// String says where l is, as one printable line, and is empty when that is not
// known.
func (l location) String() string {
	if l.Line == 0 {
		return ""
	}
	at := fmt.Sprintf("at %s:%d", dependency.PrintableText(cmp.Or(l.File, stdinName)), l.Line)
	if l.Template != "" {
		at += " (" + dependency.PrintableText(l.Template) + ")"
	}
	return at
}

// Text returns one line for each finding, a second one that says where it is if
// that is known, and then a summary line. It is empty when there is nothing to
// say. A manifest cannot add lines or control sequences to it.
func (r Report) Text() string {
	var b strings.Builder
	for _, f := range r.Findings {
		level := "ERROR"
		if f.warns() {
			level = "WARN"
		}
		fmt.Fprintf(&b, "%s %s\n", level, f.message())
		if at := r.location(f.From).String(); at != "" {
			fmt.Fprintf(&b, "  %s\n", at)
		}
	}
	b.WriteString(r.summaryLine())
	return b.String()
}

// warns reports whether f is a warning, and not a break.
func (f Finding) warns() bool {
	return f.Reason == reasonUnpinnedImage || f.Reason == reasonEmptySelector
}

// message says what f found, without its level, as one printable line.
func (f Finding) message() string {
	return f.reference() + ": " + f.problem()
}

// reference names the reference that f is about, as one printable line.
func (f Finding) reference() string {
	from := dependency.PrintableText(f.From)
	switch {
	case f.warns():
		return from + " -> " + dependency.PrintableText(f.To)
	case f.ofOwnPort():
		return fmt.Sprintf("%s (%s)", from, dependency.PrintableText(f.Reason))
	}
	return fmt.Sprintf("%s -> %s (%s)", from, dependency.PrintableText(f.To), dependency.PrintableText(f.Reason))
}

// problem says what is wrong with the reference, as one printable line.
func (f Finding) problem() string {
	switch {
	case f.Reason == reasonUnpinnedImage:
		return "image has no fixed tag or digest"
	case f.Reason == reasonEmptySelector:
		return "selects no pods in the input"
	case f.ofOwnPort():
		return fmt.Sprintf(`port "%s" not in its container`, dependency.PrintableText(f.Port))
	}
	return f.part() + "not in input"
}

// ofOwnPort reports whether f is about a port that a probe or lifecycle hook
// names: only those name a port of their own object.
func (f Finding) ofOwnPort() bool {
	return f.From == f.To && f.Port != ""
}

// part names what To lacks, and is empty when it is To that the input lacks.
func (f Finding) part() string {
	switch {
	case f.Key != "":
		return `key "` + dependency.PrintableText(f.Key) + `" `
	case f.Port != "":
		return "port " + dependency.PrintableText(f.Port) + " "
	case f.Section != "":
		return `section "` + dependency.PrintableText(f.Section) + `" `
	}
	return ""
}

// summaryLine is the last line of the outputs for people, or empty.
func (r Report) summaryLine() string {
	if summary := r.summary(); summary != "" {
		return summary + "\n"
	}
	return ""
}

func (r Report) summary() string {
	var parts []string
	images, selectors := r.count(reasonUnpinnedImage), r.count(reasonEmptySelector)
	// With skips, "0 broken references" says that the run passed.
	if len(r.Findings) > 0 || len(r.Skipped) > 0 {
		broken := len(r.Findings) - images - selectors
		parts = append(parts, counted(broken, "broken reference", "broken references"))
	}
	if images > 0 {
		parts = append(parts, counted(images, "unpinned image", "unpinned images"))
	}
	if selectors > 0 {
		parts = append(parts, counted(selectors, "empty selector", "empty selectors"))
	}
	if len(r.Skipped) > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped (%s)", len(r.Skipped), r.skipCounts()))
	}
	if r.Stale > 0 {
		parts = append(parts, counted(r.Stale, "baseline entry no longer applies", "baseline entries no longer apply"))
	}
	return strings.Join(parts, "; ")
}

// count returns how many findings have reason.
func (r Report) count(reason string) int {
	n := 0
	for _, f := range r.Findings {
		if f.Reason == reason {
			n++
		}
	}
	return n
}

func (r Report) skipCounts() string {
	counts := make(map[string]int, len(whyOrder))
	for _, s := range r.Skipped {
		counts[s.Why]++
	}
	var parts []string
	for _, why := range whyOrder {
		if counts[why] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[why], why))
		}
	}
	return strings.Join(parts, ", ")
}

func counted(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// JSON returns the findings and skips as an indented document that ends in a
// newline. ReadBaseline reads it.
func (r Report) JSON() string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	// Made, not nil, so that without entries they are empty arrays.
	doc := document{
		SchemaVersion: schemaVersion,
		Findings:      make([]locatedFinding, len(r.Findings)),
		Skipped:       make([]locatedSkip, len(r.Skipped)),
	}
	for i, f := range r.Findings {
		doc.Findings[i] = locatedFinding{f, r.location(f.From)}
	}
	for i, s := range r.Skipped {
		doc.Skipped[i] = locatedSkip{s, r.location(s.From)}
	}
	// Encoding strings and numbers into a Builder cannot fail.
	_ = enc.Encode(doc)
	return dependency.PrintableJSON(b.String())
}
