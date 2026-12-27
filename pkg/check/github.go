package check

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/HMetcalfeW/cartographer/internal/printable"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

// What GitHub decodes in a workflow command. Neither has the line breaks, as
// printable.Text leaves none.
var (
	messageEscapes = strings.NewReplacer("%", "%25")
	// A ":" or "," would end a property.
	propertyEscapes = strings.NewReplacer("%", "%25", ":", "%3A", ",", "%2C")
)

// GitHub is Text with each finding written as a GitHub workflow command, which
// marks the line of its location in a pull request. A manifest cannot add a
// command to it. Each message ends with the location too: GitHub makes only 10
// marks for errors and 10 for warnings in a step, and logs only the message.
func (r Report) GitHub() string {
	var b strings.Builder
	for _, f := range r.Findings {
		command := "error"
		if f.warns() {
			command = "warning"
		}

		at, mark, message := r.location(f.From), "", f.message()
		if text := at.String(); text != "" {
			message += "; " + text
		}
		if at.File != "" {
			// GitHub matches it with the path in the repository.
			file := filepath.ToSlash(parser.CleanPath(at.File))
			mark = fmt.Sprintf("file=%s,line=%d,", propertyEscapes.Replace(printable.Text(file)), at.Line)
		}
		fmt.Fprintf(&b, "::%s %stitle=cartographer::%s\n", command, mark, messageEscapes.Replace(message))
	}
	b.WriteString(r.summaryLine())
	return b.String()
}
