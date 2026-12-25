package dependency

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/internal/printable"
)

const (
	// diffMarker is how a sticky-comment action finds its own comment.
	diffMarker          = "<!-- cartographer-diff -->"
	diffSchemaVersion   = 1
	diffMaxTableRows    = 20
	diffMaxDiagramLinks = 40
	// diffMaxDependents bounds the table rows of the dependents of one changed
	// resource.
	diffMaxDependents = 5
	// diffMaxBytes bounds Markdown, because GitHub rejects a comment over
	// 65,536 characters and nothing bounds the length of a name.
	diffMaxBytes = 60_000
	// diffNotesBytes is kept back from diffMaxBytes for the headings, counts
	// and notes that follow a table, which are all short.
	diffNotesBytes = 1_000
	// diffMaxSectionBytes bounds the table of changes and the diagram each.
	diffMaxSectionBytes   = 30_000
	diffTableHeader       = "| Change | Resource | Depends on | Reason |\n| --- | --- | --- | --- |\n"
	diffAdded             = "+"
	diffRemoved           = "-"
	diffChanged           = "~"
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
	ChangedNodes             []ChangedNode
	AddedLinks, RemovedLinks []Link
	// Broken and Fixed are the references that the change breaks and fixes.
	// Compare leaves them empty: pkg/check finds them.
	Broken, Fixed []ReferenceChange
}

// ChangedNode is a resource that both graphs declare, with different content.
type ChangedNode struct {
	Ref
	// Was is the Ref of the old graph when the resource was renamed, which the
	// hashed name of a ConfigMap or Secret does, and zero otherwise.
	Was Ref
	// NeededBy holds the links of the new graph that end at the resource.
	NeededBy []Dependent
}

// Dependent is one reason that From needs a changed resource.
type Dependent struct {
	From   Ref
	Reason string
	// Changed says that From is itself changed or added, and Added which.
	Changed, Added bool
}

func (d Dependent) mark() string {
	switch {
	case d.Added:
		return ", added"
	case d.Changed:
		return ", also changed"
	}
	return ""
}

// diffChange is one row of the output, safe to print: an added, removed or
// changed resource, an added or removed link, or a dependent.
type diffChange struct {
	// sign is empty for a dependent, whose to is the resource that changed.
	sign string
	from string
	// to and reason are empty for a resource.
	to, reason string
	// mark says that a dependent is itself changed or added.
	mark string
	// was is the old name of a renamed resource.
	was string
	// neededBy holds the dependents of a changed resource.
	neededBy []diffChange
}

func (c diffChange) label() string {
	switch {
	case c.sign == "":
		return "needs it"
	case c.to == "":
		return c.sign + " resource"
	}
	return c.sign + " link"
}

// line is the row as Text writes it.
func (c diffChange) line() string {
	switch {
	case c.sign == "":
		return fmt.Sprintf("    needed by %s (%s)%s", c.from, c.reason, c.mark)
	case c.to == "":
		return c.label() + " " + c.from + renamedFrom(c.was)
	}
	return fmt.Sprintf("%s %s -> %s (%s)", c.label(), c.from, c.to, c.reason)
}

func (c diffChange) tableRow() string {
	return fmt.Sprintf("| %s | %s | %s | %s |\n",
		c.label(), diffCell(c.from)+renamedFrom(diffCell(c.was)), diffCell(c.to), diffCell(c.reason))
}

// renamedFrom follows the name of a resource that had another one.
func renamedFrom(was string) string {
	if was == "" {
		return ""
	}
	return " (was " + was + ")"
}

// tableRows is the row of a change, followed by those of its first dependents
// and, if it has more, one that says how many.
func (c diffChange) tableRows() string {
	var sb strings.Builder
	sb.WriteString(c.tableRow())
	shown := min(len(c.neededBy), diffMaxDependents)
	for _, dep := range c.neededBy[:shown] {
		sb.WriteString(dep.tableRow())
	}
	if more := len(c.neededBy) - shown; more > 0 {
		fmt.Fprintf(&sb, "| needs it | and %d more | %s |  |\n", more, diffCell(c.from))
	}
	return sb.String()
}

type diffSides[T any] struct {
	Added   []T `json:"added"`
	Removed []T `json:"removed"`
}

// diffLink is a JSONEdge without optional, which Compare does not look at.
type diffLink struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

type diffResources struct {
	diffSides[string]
	Changed []diffChangedResource `json:"changed"`
}

type diffChangedResource struct {
	ID       string          `json:"id"`
	Was      string          `json:"was,omitempty"`
	NeededBy []diffDependent `json:"neededBy"`
}

type diffDependent struct {
	From    string `json:"from"`
	Reason  string `json:"reason"`
	Changed bool   `json:"changed"`
}

type diffDocument struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Resources     diffResources       `json:"resources"`
	Links         diffSides[diffLink] `json:"links"`
	Broken        []any               `json:"broken"`
	Fixed         []any               `json:"fixed"`
}

// linkID is what makes a link the same in two graphs.
type linkID struct{ from, to, reason string }

// Compare reports the declared resources and the links that only one of before
// and after has, and the declared resources that both have with different
// content. Either may be nil, which is the same as empty. They are matched by ID
// and not by Ref: an ID is what is printed, and it leaves out built-in API
// groups, so an object that moves between them is neither added nor removed.
// A ConfigMap or Secret that only its hashed name tells apart from a removed one
// is one changed resource, and its links are compared under the new ID, unless
// after still refers to the old name or both declare another hash of the base.
func Compare(before, after *Graph) Diff {
	oldNodes, newNodes := declaredRefs(before), declaredRefs(after)
	oldLinks, newLinks := linkSet(before), linkSet(after)
	d := Diff{
		AddedNodes:   onlyIn(newNodes, oldNodes, compareRefs),
		RemovedNodes: onlyIn(oldNodes, newNodes, compareRefs),
		AddedLinks:   onlyIn(newLinks, oldLinks, compareLinks),
		RemovedLinks: onlyIn(oldLinks, newLinks, compareLinks),
	}
	was := d.pairHashed(oldNodes, newNodes, newLinks)
	changed := changedRefs(before, after, oldNodes, newNodes)
	for ref := range was {
		changed[ref.ID()] = ref
	}
	d.ChangedNodes = withDependents(changed, oldNodes, newNodes, newLinks)
	for i, n := range d.ChangedNodes {
		d.ChangedNodes[i].Was = was[n.Ref]
	}

	slog.Debug("Compared graphs",
		"resources", len(d.AddedNodes)+len(d.RemovedNodes)+len(d.ChangedNodes),
		"links", len(d.AddedLinks)+len(d.RemovedLinks))

	return d
}

// declaredRefs maps the ID of each declared node to its Ref. Of two that share
// an ID, the later in Nodes stands for both.
func declaredRefs(g *Graph) map[string]Ref {
	refs := make(map[string]Ref)
	if g == nil {
		return refs
	}
	for _, n := range g.Nodes {
		if n.Declared {
			refs[n.ID()] = n.Ref
		}
	}
	return refs
}

func linkSet(g *Graph) map[linkID]Link {
	links := make(map[linkID]Link)
	if g == nil {
		return links
	}
	for _, e := range g.Edges {
		for _, r := range e.Reasons {
			links[linkID{e.From.ID(), e.To.ID(), r.Name}] = Link{From: e.From, To: e.To, Reason: r.Name}
		}
	}
	return links
}

// changedRefs returns, by ID, the resources that both graphs declare with
// different content. The Refs are those of after.
func changedRefs(before, after *Graph, oldNodes, newNodes map[string]Ref) map[string]Ref {
	changed := make(map[string]Ref)
	for id, ref := range newNodes {
		old, ok := oldNodes[id]
		if ok && !slices.EqualFunc(before.Objects(old), after.Objects(ref), sameContent) {
			changed[id] = ref
		}
	}
	return changed
}

// sameContent compares all but metadata and status, and of the metadata the
// annotations, which can hold settings such as the IAM role of a ServiceAccount.
// Labels alone, such as a new chart version, would mark most of an upgrade.
func sameContent(a, b *unstructured.Unstructured) bool {
	return sameBody(a.Object, b.Object) && reflect.DeepEqual(annotationsOf(a), annotationsOf(b))
}

func sameBody(a, b map[string]any) bool {
	ignored := func(key string) bool { return key == "metadata" || key == "status" }
	for key, value := range a {
		if other, ok := b[key]; !ignored(key) && (!ok || !reflect.DeepEqual(value, other)) {
			return false
		}
	}
	for key := range b {
		if _, ok := a[key]; !ignored(key) && !ok {
			return false
		}
	}
	return true
}

// annotationsOf returns nil for no annotations, however that is written. Not
// GetAnnotations, which drops them all if one value is not a string.
func annotationsOf(obj *unstructured.Unstructured) any {
	value, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "metadata", "annotations")
	if m, ok := value.(map[string]any); ok && len(m) == 0 {
		return nil
	}
	return value
}

// withDependents returns the changed resources sorted by ID, each with the links
// of the new graph that end at it.
func withDependents(changed, oldNodes, newNodes map[string]Ref, newLinks map[linkID]Link) []ChangedNode {
	neededBy := make(map[string][]Dependent)
	for id, l := range newLinks {
		if _, ok := changed[id.to]; !ok {
			continue
		}
		// An owner that no input declares has a link too, and is not added.
		_, declared := newNodes[id.from]
		_, existed := oldNodes[id.from]
		_, isChanged := changed[id.from]
		// A renamed resource has no old node of its new ID, but is changed.
		added := declared && !existed && !isChanged
		neededBy[id.to] = append(neededBy[id.to],
			Dependent{From: l.From, Reason: l.Reason, Changed: isChanged || added, Added: added})
	}

	var nodes []ChangedNode
	for _, id := range slices.Sorted(maps.Keys(changed)) {
		slices.SortFunc(neededBy[id], compareDependents)
		nodes = append(nodes, ChangedNode{Ref: changed[id], NeededBy: neededBy[id]})
	}
	return nodes
}

func compareDependents(a, b Dependent) int {
	return cmp.Or(compareRefs(a.From, b.From), strings.Compare(a.Reason, b.Reason))
}

// onlyIn returns the values of a whose keys b lacks, sorted.
func onlyIn[K comparable, V any](a, b map[K]V, compare func(V, V) int) []V {
	var only []V
	for k, v := range a {
		if _, ok := b[k]; !ok {
			only = append(only, v)
		}
	}
	slices.SortFunc(only, compare)
	return only
}

func compareLinks(a, b Link) int {
	return cmp.Or(compareRefs(a.From, b.From), compareRefs(a.To, b.To), strings.Compare(a.Reason, b.Reason))
}

// Empty reports whether nothing changed. A broken or fixed reference is a
// change, also when what made it is left out of the graphs.
func (d Diff) Empty() bool {
	return d.resourceCount()+len(d.AddedLinks)+len(d.RemovedLinks)+len(d.Broken)+len(d.Fixed) == 0
}

func (d Diff) resourceCount() int {
	return len(d.AddedNodes) + len(d.RemovedNodes) + len(d.ChangedNodes)
}

// Text writes one line for each change, resources first, then those about
// broken and fixed references, and then a summary. It is empty when nothing
// changed.
func (d Diff) Text() string {
	if d.Empty() {
		return ""
	}
	var sb strings.Builder
	for _, c := range append(d.resourceChanges(), d.linkChanges()...) {
		sb.WriteString(c.line() + "\n")
		for _, dep := range c.neededBy {
			sb.WriteString(dep.line() + "\n")
		}
	}
	sb.WriteString(d.referenceLines())
	sb.WriteString(d.summary() + "\n")
	return sb.String()
}

func (d Diff) summary() string {
	var parts []string
	if n := d.resourceCount(); n > 0 {
		parts = append(parts, countOf(n, "resource"))
	}
	if n := len(d.AddedLinks) + len(d.RemovedLinks); n > 0 {
		parts = append(parts, countOf(n, "link"))
	}
	var clauses []string
	if len(parts) > 0 {
		clauses = append(clauses, strings.Join(parts, " and ")+" changed")
	}
	if references := d.referenceSummary(); references != "" {
		clauses = append(clauses, references)
	}
	return strings.Join(clauses, "; ")
}

func (d Diff) resourceChanges() []diffChange {
	changes := make([]diffChange, 0, len(d.AddedNodes)+len(d.RemovedNodes))
	add := func(sign string, refs []Ref) {
		for _, r := range refs {
			changes = append(changes, diffChange{sign: sign, from: printable.Text(r.ID())})
		}
	}
	add(diffAdded, d.AddedNodes)
	add(diffRemoved, d.RemovedNodes)
	return append(changes, d.changedResources()...)
}

func (d Diff) changedResources() []diffChange {
	changes := make([]diffChange, len(d.ChangedNodes))
	for i, n := range d.ChangedNodes {
		c := diffChange{sign: diffChanged, from: printable.Text(n.ID()), was: printable.Text(n.Was.Name)}
		for _, dep := range n.NeededBy {
			c.neededBy = append(c.neededBy, diffChange{
				from:   printable.Text(dep.From.ID()),
				to:     c.from,
				reason: printable.Text(dep.Reason),
				mark:   dep.mark(),
			})
		}
		changes[i] = c
	}
	return changes
}

func (d Diff) linkChanges() []diffChange {
	changes := make([]diffChange, 0, len(d.AddedLinks)+len(d.RemovedLinks))
	add := func(sign string, links []Link) {
		for _, l := range links {
			changes = append(changes, diffChange{
				sign:   sign,
				from:   printable.Text(l.From.ID()),
				to:     printable.Text(l.To.ID()),
				reason: printable.Text(l.Reason),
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
		Resources: diffResources{
			diffSides: diffSides[string]{Added: refIDs(d.AddedNodes), Removed: refIDs(d.RemovedNodes)},
			Changed:   jsonChanged(d.ChangedNodes),
		},
		Links:  diffSides[diffLink]{Added: jsonLinks(d.AddedLinks), Removed: jsonLinks(d.RemovedLinks)},
		Broken: referenceValues(d.Broken),
		Fixed:  referenceValues(d.Fixed),
	}, "", "  ")
	return printable.JSON(string(data))
}

func refIDs(refs []Ref) []string {
	ids := make([]string, len(refs))
	for i, r := range refs {
		ids[i] = r.ID()
	}
	return ids
}

func jsonChanged(nodes []ChangedNode) []diffChangedResource {
	out := make([]diffChangedResource, len(nodes))
	for i, n := range nodes {
		neededBy := make([]diffDependent, len(n.NeededBy))
		for j, d := range n.NeededBy {
			neededBy[j] = diffDependent{From: d.From.ID(), Reason: d.Reason, Changed: d.Changed}
		}
		out[i] = diffChangedResource{ID: n.ID(), NeededBy: neededBy}
		if n.Was != (Ref{}) {
			out[i].Was = n.Was.ID()
		}
	}
	return out
}

func jsonLinks(links []Link) []diffLink {
	out := make([]diffLink, len(links))
	for i, l := range links {
		out[i] = diffLink{From: l.From.ID(), To: l.To.ID(), Reason: l.Reason}
	}
	return out
}

// Markdown writes a pull request comment: the broken and fixed references, the
// counts, a table of the first changes and a collapsed Mermaid diagram of the
// changed links.
func (d Diff) Markdown() string {
	var sb strings.Builder
	sb.WriteString(diffMarker + "\n")
	if d.Empty() {
		sb.WriteString("No dependency changes.\n")
		return sb.String()
	}
	d.writeReferences(&sb)
	fmt.Fprintf(&sb, "### Resources: %d added, %d removed, %d changed · Links: %d added, %d removed\n\n",
		len(d.AddedNodes), len(d.RemovedNodes), len(d.ChangedNodes), len(d.AddedLinks), len(d.RemovedLinks))
	writeDiffTable(&sb, append(d.resourceChanges(), d.linkChanges()...))
	writeDiffDiagram(&sb, d.AddedLinks, d.RemovedLinks)
	return sb.String()
}

func writeDiffTable(sb *strings.Builder, changes []diffChange) {
	// Only references changed.
	if len(changes) == 0 {
		return
	}
	maxLen := min(sb.Len()+diffMaxSectionBytes, diffMaxBytes-diffNotesBytes)
	writeTable(sb, diffTableHeader, changes, diffChange.tableRows, maxLen)
}

// writeTable writes header and the rows of at most diffMaxTableRows items,
// stopping before one that would make sb longer than maxLen, and then says how
// many items it left out.
func writeTable[T any](sb *strings.Builder, header string, items []T, rows func(T) string, maxLen int) {
	sb.WriteString(header)
	shown := 0
	for _, item := range items[:min(len(items), diffMaxTableRows)] {
		text := rows(item)
		if sb.Len()+len(text) > maxLen {
			break
		}
		sb.WriteString(text)
		shown++
	}
	// The blank line keeps GitHub from reading this as one more row.
	if more := len(items) - shown; more > 0 {
		fmt.Fprintf(sb, "\nand %d more\n", more)
	}
}

func diffCell(s string) string {
	if s == "" {
		return ""
	}
	return "`" + diffCellEscaper.Replace(s) + "`"
}

func writeDiffDiagram(sb *strings.Builder, added, removed []Link) {
	if len(added)+len(removed) == 0 {
		return
	}
	diagram := diffDiagram(added, removed)
	// One more byte for the line break before it.
	if len(diagram) > diffMaxSectionBytes || sb.Len()+1+len(diagram) >= diffMaxBytes {
		diagram = "The diagram is too large to show.\n"
	}
	sb.WriteString("\n" + diagram)
}

// diffDiagram draws added links solid and removed ones dotted, in a collapsed
// block.
func diffDiagram(added, removed []Link) string {
	title := "Diagram of the changed links"
	if total := len(added) + len(removed); total > diffMaxDiagramLinks {
		title = fmt.Sprintf("Diagram of the first %d of %d changed links", diffMaxDiagramLinks, total)
	}
	added = added[:min(len(added), diffMaxDiagramLinks)]
	removed = removed[:min(len(removed), diffMaxDiagramLinks-len(added))]
	links := slices.Concat(added, removed)

	var sb strings.Builder
	fmt.Fprintf(&sb, "<details>\n<summary>%s</summary>\n\n```mermaid\nflowchart LR\n", title)
	ids := writeDiffDiagramNodes(&sb, links)
	for i, l := range links {
		arrow := diffMermaidSolidArrow
		if i >= len(added) {
			arrow = diffMermaidDotArrow
		}
		// Quoted so that a "|" cannot end the label.
		fmt.Fprintf(&sb, "    %s %s |\"%s\"| %s\n",
			ids[l.From.ID()], arrow, mermaidText(l.Reason), ids[l.To.ID()])
	}
	sb.WriteString("```\n\n</details>\n")
	return sb.String()
}

// writeDiffDiagramNodes declares the ends of links and returns their Mermaid
// IDs, keyed by ID and not by label: two names can be printed the same.
func writeDiffDiagramNodes(sb *strings.Builder, links []Link) map[string]string {
	names := make([]string, 0, 2*len(links))
	for _, l := range links {
		names = append(names, l.From.ID(), l.To.ID())
	}
	slices.Sort(names)
	names = slices.Compact(names)

	ids := make(map[string]string, len(names))
	for i, name := range names {
		ids[name] = fmt.Sprintf("n%d", i+1)
		fmt.Fprintf(sb, "    %s[\"%s\"]\n", ids[name], mermaidText(name))
	}
	return ids
}
