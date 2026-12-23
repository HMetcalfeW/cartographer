package check

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const schemaVersion = 1

type document struct {
	SchemaVersion int       `json:"schemaVersion"`
	Findings      []Finding `json:"findings"`
	Skipped       []Skip    `json:"skipped"`
}

// Text returns one line for each finding and then a summary line. It is empty
// when there is nothing to say. A manifest cannot add lines or control
// sequences to it.
func (r Report) Text() string {
	var b strings.Builder
	for _, f := range r.Findings {
		if f.Reason == reasonUnpinnedImage {
			fmt.Fprintf(&b, "WARN %s -> %s: image has no fixed tag or digest\n",
				dependency.PrintableText(f.From), dependency.PrintableText(f.To))
			continue
		}
		fmt.Fprintf(&b, "ERROR %s -> %s (%s): %snot in input\n",
			dependency.PrintableText(f.From), dependency.PrintableText(f.To), dependency.PrintableText(f.Reason), f.part())
	}
	if summary := r.summary(); summary != "" {
		b.WriteString(summary + "\n")
	}
	return b.String()
}

// part names what To lacks, and is empty when it is To that the input lacks.
func (f Finding) part() string {
	switch {
	case f.Key != "":
		return `key "` + dependency.PrintableText(f.Key) + `" `
	case f.Port != "":
		return "port " + dependency.PrintableText(f.Port) + " "
	}
	return ""
}

func (r Report) summary() string {
	var parts []string
	images := r.imageFindings()
	// With skips, "0 broken references" says that the run passed.
	if len(r.Findings) > 0 || len(r.Skipped) > 0 {
		parts = append(parts, counted(len(r.Findings)-images, "broken reference", "broken references"))
	}
	if images > 0 {
		parts = append(parts, counted(images, "unpinned image", "unpinned images"))
	}
	if len(r.Skipped) > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped (%s)", len(r.Skipped), r.skipCounts()))
	}
	if r.Stale > 0 {
		parts = append(parts, counted(r.Stale, "baseline entry no longer applies", "baseline entries no longer apply"))
	}
	return strings.Join(parts, "; ")
}

func (r Report) imageFindings() int {
	n := 0
	for _, f := range r.Findings {
		if f.Reason == reasonUnpinnedImage {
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
	// Encoding strings into a Builder cannot fail. The appends turn nil slices
	// into empty arrays.
	_ = enc.Encode(document{
		SchemaVersion: schemaVersion,
		Findings:      append([]Finding{}, r.Findings...),
		Skipped:       append([]Skip{}, r.Skipped...),
	})
	return dependency.PrintableJSON(b.String())
}
