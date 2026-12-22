package dependency

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	log "github.com/sirupsen/logrus"
)

const (
	// diffMarker is how a sticky-comment action finds its own comment.
	diffMarker            = "<!-- cartographer-diff -->"
	diffSchemaVersion     = 1
	diffMaxTableRows      = 20
	diffMaxDiagramLinks   = 40
	diffAdded             = "+"
	diffRemoved           = "-"
	diffMermaidSolidArrow = "-->"
	diffMermaidDotArrow   = "-.->"
)

var (
	// A code span leaves HTML, mentions and links inert, so only the two
	// characters that can still end the span or the table cell are replaced.
	diffCellEscaper = strings.NewReplacer("`", `\x60`, "|", `\x7c`)
)

// Link is one reason From depends on To.
type Link struct {
	From, To Ref
	Reason   string
}

// Diff is what changed from one graph to another. Compare sorts each list by ID.
type Diff struct {
	AddedNodes, RemovedNodes []Ref
	AddedLinks, RemovedLinks []Link
}

// diffChange is one added or removed resource or link, safe to print.
type diffChange struct {
	sign string
	from string
	// to and reason are empty for a resource.
	to, reason string
}

func (c diffChange) noun() string {
	if c.to == "" {
		return "resource"
	}
	return "link"
}

type diffSides[T any] struct {
	Added   []T `json:"added"`
	Removed []T `json:"removed"`
}

type diffDocument struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Resources     diffSides[string]   `json:"resources"`
	Links         diffSides[JSONEdge] `json:"links"`
}

// Compare reports the declared resources and the links that only one of before
// and after has. Either may be nil, which is the same as empty.
func Compare(before, after *Graph) Diff {
	oldNodes, newNodes := declaredRefs(before), declaredRefs(after)
	oldLinks, newLinks := linkSet(before), linkSet(after)
	d := Diff{
		AddedNodes:   onlyIn(newNodes, oldNodes, compareRefs),
		RemovedNodes: onlyIn(oldNodes, newNodes, compareRefs),
		AddedLinks:   onlyIn(newLinks, oldLinks, compareLinks),
		RemovedLinks: onlyIn(oldLinks, newLinks, compareLinks),
	}

	log.WithFields(log.Fields{
		"func":      "Compare",
		"resources": len(d.AddedNodes) + len(d.RemovedNodes),
		"links":     len(d.AddedLinks) + len(d.RemovedLinks),
	}).Debug("Compared graphs")

	return d
}

func declaredRefs(g *Graph) map[Ref]bool {
	refs := make(map[Ref]bool)
	if g == nil {
		return refs
	}
	for _, n := range g.Nodes {
		if n.Declared {
			refs[n.Ref] = true
		}
	}
	return refs
}

func linkSet(g *Graph) map[Link]bool {
	links := make(map[Link]bool)
	if g == nil {
		return links
	}
	for _, e := range g.Edges {
		for _, r := range e.Reasons {
			links[Link{From: e.From, To: e.To, Reason: r.Name}] = true
		}
	}
	return links
}

// onlyIn returns the keys of a that b lacks, sorted.
func onlyIn[T comparable](a, b map[T]bool, compare func(T, T) int) []T {
	var only []T
	for k := range a {
		if !b[k] {
			only = append(only, k)
		}
	}
	slices.SortFunc(only, compare)
	return only
}

func compareLinks(a, b Link) int {
	return cmp.Or(compareRefs(a.From, b.From), compareRefs(a.To, b.To), strings.Compare(a.Reason, b.Reason))
}

// Empty reports whether nothing changed.
func (d Diff) Empty() bool {
	return len(d.AddedNodes)+len(d.RemovedNodes)+len(d.AddedLinks)+len(d.RemovedLinks) == 0
}

// Text writes one line for each change, resources first, and then a summary.
// It is empty when nothing changed.
func (d Diff) Text() string {
	if d.Empty() {
		return ""
	}
	var sb strings.Builder
	for _, c := range append(d.resourceChanges(), d.linkChanges()...) {
		fmt.Fprintf(&sb, "%s %s %s", c.sign, c.noun(), c.from)
		if c.to != "" {
			fmt.Fprintf(&sb, " -> %s (%s)", c.to, c.reason)
		}
		sb.WriteByte('\n')
	}
	sb.WriteString(d.summary() + "\n")
	return sb.String()
}

func (d Diff) summary() string {
	var parts []string
	if n := len(d.AddedNodes) + len(d.RemovedNodes); n > 0 {
		parts = append(parts, countOf(n, "resource"))
	}
	if n := len(d.AddedLinks) + len(d.RemovedLinks); n > 0 {
		parts = append(parts, countOf(n, "link"))
	}
	return strings.Join(parts, " and ") + " changed"
}

func (d Diff) resourceChanges() []diffChange {
	changes := make([]diffChange, 0, len(d.AddedNodes)+len(d.RemovedNodes))
	add := func(sign string, refs []Ref) {
		for _, r := range refs {
			changes = append(changes, diffChange{sign: sign, from: printableText(r.ID())})
		}
	}
	add(diffAdded, d.AddedNodes)
	add(diffRemoved, d.RemovedNodes)
	return changes
}

func (d Diff) linkChanges() []diffChange {
	changes := make([]diffChange, 0, len(d.AddedLinks)+len(d.RemovedLinks))
	add := func(sign string, links []Link) {
		for _, l := range links {
			changes = append(changes, diffChange{
				sign:   sign,
				from:   printableText(l.From.ID()),
				to:     printableText(l.To.ID()),
				reason: printableText(l.Reason),
			})
		}
	}
	add(diffAdded, d.AddedLinks)
	add(diffRemoved, d.RemovedLinks)
	return changes
}

// JSON writes the changes with the names as the manifests have them. No array
// is null.
func (d Diff) JSON() string {
	data, _ := json.MarshalIndent(diffDocument{
		SchemaVersion: diffSchemaVersion,
		Resources:     diffSides[string]{Added: refIDs(d.AddedNodes), Removed: refIDs(d.RemovedNodes)},
		Links:         diffSides[JSONEdge]{Added: jsonLinks(d.AddedLinks), Removed: jsonLinks(d.RemovedLinks)},
	}, "", "  ")
	return string(data)
}

func refIDs(refs []Ref) []string {
	ids := make([]string, len(refs))
	for i, r := range refs {
		ids[i] = r.ID()
	}
	return ids
}

func jsonLinks(links []Link) []JSONEdge {
	edges := make([]JSONEdge, len(links))
	for i, l := range links {
		edges[i] = JSONEdge{From: l.From.ID(), To: l.To.ID(), Reason: l.Reason}
	}
	return edges
}

// Markdown writes a pull request comment: the counts, a table of the first
// changes and a collapsed Mermaid diagram of the changed links.
func (d Diff) Markdown() string {
	var sb strings.Builder
	sb.WriteString(diffMarker + "\n")
	if d.Empty() {
		sb.WriteString("No dependency changes.\n")
		return sb.String()
	}
	fmt.Fprintf(&sb, "### Resources: %d added, %d removed · Links: %d added, %d removed\n\n",
		len(d.AddedNodes), len(d.RemovedNodes), len(d.AddedLinks), len(d.RemovedLinks))
	links := d.linkChanges()
	writeDiffTable(&sb, append(d.resourceChanges(), links...))
	writeDiffDiagram(&sb, links)
	return sb.String()
}

func writeDiffTable(sb *strings.Builder, changes []diffChange) {
	sb.WriteString("| Change | Resource | Depends on | Reason |\n| --- | --- | --- | --- |\n")
	for _, c := range changes[:min(len(changes), diffMaxTableRows)] {
		fmt.Fprintf(sb, "| %s %s | %s | %s | %s |\n",
			c.sign, c.noun(), diffCell(c.from), diffCell(c.to), diffCell(c.reason))
	}
	// The blank line keeps GitHub from reading this as one more row.
	if more := len(changes) - diffMaxTableRows; more > 0 {
		fmt.Fprintf(sb, "\nand %d more\n", more)
	}
}

func diffCell(s string) string {
	if s == "" {
		return ""
	}
	return "`" + diffCellEscaper.Replace(s) + "`"
}

// writeDiffDiagram draws added links solid and removed ones dotted.
func writeDiffDiagram(sb *strings.Builder, links []diffChange) {
	if len(links) == 0 {
		return
	}
	title := "Diagram of the changed links"
	if len(links) > diffMaxDiagramLinks {
		title = fmt.Sprintf("Diagram of the first %d of %d changed links", diffMaxDiagramLinks, len(links))
		links = links[:diffMaxDiagramLinks]
	}
	fmt.Fprintf(sb, "\n<details>\n<summary>%s</summary>\n\n```mermaid\nflowchart LR\n", title)
	ids := writeDiffDiagramNodes(sb, links)
	for _, l := range links {
		arrow := diffMermaidSolidArrow
		if l.sign == diffRemoved {
			arrow = diffMermaidDotArrow
		}
		// Quoted, unlike in GenerateMermaid, so that a "|" cannot end the label.
		fmt.Fprintf(sb, "    %s %s |\"%s\"| %s\n", ids[l.from], arrow, mermaidEscaper.Replace(l.reason), ids[l.to])
	}
	sb.WriteString("```\n\n</details>\n")
}

// writeDiffDiagramNodes declares the ends of links and returns their Mermaid IDs.
func writeDiffDiagramNodes(sb *strings.Builder, links []diffChange) map[string]string {
	names := make([]string, 0, 2*len(links))
	for _, l := range links {
		names = append(names, l.from, l.to)
	}
	slices.Sort(names)
	names = slices.Compact(names)

	ids := make(map[string]string, len(names))
	for i, name := range names {
		ids[name] = fmt.Sprintf("n%d", i+1)
		fmt.Fprintf(sb, "    %s[\"%s\"]\n", ids[name], mermaidEscaper.Replace(name))
	}
	return ids
}
