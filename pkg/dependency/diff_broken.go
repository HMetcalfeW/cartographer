package dependency

import (
	"fmt"
	"strings"
)

const (
	diffBrokenHeader = "### Broken by this change\n\n| Reference | Problem |\n| --- | --- |\n"
)

// ReferenceChange is a reference that a change breaks or fixes. Its maker is
// pkg/check, so that a new field of a finding needs no change here.
type ReferenceChange struct {
	// Reference says what refers to what, Problem what is wrong with that, and
	// Location where the one that refers is declared, which is empty when that
	// is not known. All three are printable.
	Reference, Problem, Location string
	// JSON is the entry as the JSON output writes it.
	JSON any
}

// referenceLines are the lines of Text about broken and fixed references.
func (d Diff) referenceLines() string {
	var sb strings.Builder
	write := func(mark string, changes []ReferenceChange) {
		for _, c := range changes {
			fmt.Fprintf(&sb, "%s reference %s: %s\n", mark, c.Reference, c.Problem)
			if c.Location != "" {
				fmt.Fprintf(&sb, "    %s\n", c.Location)
			}
		}
	}
	write("! broken", d.Broken)
	write("* fixed", d.Fixed)
	return sb.String()
}

// referenceSummary counts the broken and fixed references, or is empty.
func (d Diff) referenceSummary() string {
	var parts []string
	if n := len(d.Broken); n > 0 {
		parts = append(parts, countOf(n, "reference")+" broken")
	}
	switch n := len(d.Fixed); {
	case n == 0:
	case len(parts) == 0:
		parts = append(parts, countOf(n, "reference")+" fixed")
	default:
		parts = append(parts, fmt.Sprintf("%d fixed", n))
	}
	return strings.Join(parts, ", ")
}

// writeReferences writes what Markdown says of broken and fixed references,
// which comes first and so is the last to be cut.
func (d Diff) writeReferences(sb *strings.Builder) {
	d.writeBrokenTable(sb)
	if n := len(d.Fixed); n > 0 {
		fmt.Fprintf(sb, "Fixes %s\n\n", countOf(n, "broken reference"))
	}
}

func (d Diff) writeBrokenTable(sb *strings.Builder) {
	if len(d.Broken) == 0 {
		return
	}
	sb.WriteString(diffBrokenHeader)
	shown := 0
	for _, c := range d.Broken[:min(len(d.Broken), diffMaxTableRows)] {
		row := fmt.Sprintf("| %s | %s |\n", diffCell(c.Reference), diffCell(c.Problem))
		if sb.Len()+len(row) > diffMaxBytes-diffNotesBytes {
			break
		}
		sb.WriteString(row)
		shown++
	}
	if more := len(d.Broken) - shown; more > 0 {
		fmt.Fprintf(sb, "\nand %d more\n", more)
	}
	sb.WriteString("\n")
}

// referenceValues returns the JSON values of changes, and never nil, so that
// without any it is written as an empty array.
func referenceValues(changes []ReferenceChange) []any {
	values := make([]any, len(changes))
	for i, c := range changes {
		values[i] = c.JSON
	}
	return values
}
