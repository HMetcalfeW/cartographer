package check

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// What GitHub decodes in a workflow command. Neither has the line breaks, as
// dependency.PrintableText leaves none.
var (
	messageEscapes = strings.NewReplacer("%", "%25")
	// A ":" or "," would end a property.
	propertyEscapes = strings.NewReplacer("%", "%25", ":", "%3A", ",", "%2C")
)

// GitHub is Text with each finding written as a GitHub workflow command, which
// marks the line of its location in a pull request. A manifest cannot add a
// command to it.
func (r Report) GitHub() string {
	var b strings.Builder
	for _, f := range r.Findings {
		command := "error"
		if f.warns() {
			command = "warning"
		}

		at, mark, message := r.location(f.From), "", f.message()
		if at.File != "" {
			// GitHub matches it with the path in the repository.
			file := filepath.ToSlash(filepath.Clean(at.File))
			mark = fmt.Sprintf("file=%s,line=%d,", propertyEscapes.Replace(dependency.PrintableText(file)), at.Line)
		}
		if at.Template != "" {
			message += " (from " + dependency.PrintableText(at.Template) + ")"
		}
		fmt.Fprintf(&b, "::%s %stitle=cartographer::%s\n", command, mark, messageEscapes.Replace(message))
	}
	b.WriteString(r.summaryLine())
	return b.String()
}
