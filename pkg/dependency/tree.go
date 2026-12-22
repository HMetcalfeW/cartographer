package dependency

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	log "github.com/sirupsen/logrus"
)

const (
	treeBranch     = "├─ "
	treeLastBranch = "└─ "
	treeTrunk      = "│  "
	treeGap        = "   "
	// treeIndent is the width of each of the four above, in runes.
	treeIndent = 3
)

// TreeOptions adjusts GenerateTree.
type TreeOptions struct {
	Title  string // first word of the header; empty leaves it out
	Roots  []Ref  // empty means every node that nothing points at
	Invert bool   // walk edges backwards: children are what depends on the node
	Bare   bool   // no header and no count of unlinked resources
}

// treeLink is one edge, read in the direction the tree grows.
type treeLink struct {
	to      Ref
	reasons []Reason
}

type treeLine struct {
	depth int
	// last says that no sibling follows, so no trunk is drawn below this line.
	last    bool
	label   string
	reasons string
}

func (l treeLine) width() int { return l.depth*treeIndent + utf8.RuneCountInString(l.label) }

type treeWalk struct {
	children map[Ref][]treeLink
	names    map[Ref]string
	// declared has a key for every node of the graph.
	declared map[Ref]bool
	printed  map[Ref]bool
	lines    []treeLine
	repeated bool
}

// GenerateTree writes the graph as a text tree with the reasons for each edge
// in a column. A node is expanded the first time it is printed and marked
// "(*)" after that, so shared nodes and cycles end. A root in opts.Roots that
// is not a node of g is left out. Without roots, nodes that reach each other
// count as one group, and each group that no edge enters gives one root, its
// first node in ID order. opts.Invert reads every edge backwards, for the roots
// too.
func GenerateTree(g *Graph, opts TreeOptions) string {
	w := newTreeWalk(g, opts.Invert)
	linked := g.Connected()
	if len(opts.Roots) == 0 {
		w.walkAll(linked)
	}
	for _, root := range opts.Roots {
		if _, ok := w.declared[root]; ok {
			w.walk(root)
		}
	}

	var sb strings.Builder
	if !opts.Bare {
		writeTreeHeader(&sb, g, opts.Title)
	}
	if len(w.lines) > 0 {
		startTreeSection(&sb)
		writeTreeLines(&sb, w.lines)
	}
	unlinked := 0
	if !opts.Bare {
		unlinked = w.countHidden(g.Nodes, linked)
	}
	writeTreeFooter(&sb, w.repeated, unlinked)

	log.WithFields(log.Fields{
		"func":  "GenerateTree",
		"lines": len(w.lines),
	}).Debug("Generated tree")

	return sb.String()
}

func newTreeWalk(g *Graph, invert bool) *treeWalk {
	w := &treeWalk{
		children: make(map[Ref][]treeLink),
		// All nodes, not only the linked ones, so that the names show a
		// namespace exactly when the header counts more than one.
		names:    displayNames(g.Nodes),
		declared: make(map[Ref]bool, len(g.Nodes)),
		printed:  make(map[Ref]bool, len(g.Nodes)),
	}
	for _, n := range g.Nodes {
		w.declared[n.Ref] = n.Declared
		w.names[n.Ref] = printableText(w.names[n.Ref])
	}
	for _, e := range g.Edges {
		from, to := e.From, e.To
		if invert {
			from, to = to, from
		}
		w.children[from] = append(w.children[from], treeLink{to, e.Reasons})
	}
	return w
}

// walkAll prints every node of linked from one root for each strongly connected
// component that no edge enters, the component's first node in ID order.
func (w *treeWalk) walkAll(linked []Node) {
	roots := w.sourceRoots(linked)
	for _, n := range linked {
		if roots[n.Ref] {
			w.walk(n.Ref)
		}
	}
}

// sourceRoots finds those roots in two passes, each following an edge at most
// once. linked is in ID order and nothing leads into a source component from
// outside, so the depth-first search of finishOrder enters it at its first node
// in ID order, which therefore finishes last of the component. Going back
// through the finish order, the nodes that no earlier one reaches are exactly
// those.
func (w *treeWalk) sourceRoots(linked []Node) map[Ref]bool {
	order := w.finishOrder(linked)
	roots := make(map[Ref]bool)
	reached := make(map[Ref]bool, len(linked))
	for i := len(order) - 1; i >= 0; i-- {
		if !reached[order[i]] {
			roots[order[i]] = true
			w.reach(order[i], reached)
		}
	}
	return roots
}

// finishOrder returns the nodes in the order a depth-first search leaves them.
func (w *treeWalk) finishOrder(linked []Node) []Ref {
	type frame struct {
		ref  Ref
		next int
	}
	order := make([]Ref, 0, len(linked))
	seen := make(map[Ref]bool, len(linked))
	for _, n := range linked {
		if seen[n.Ref] {
			continue
		}
		seen[n.Ref] = true
		stack := []frame{{ref: n.Ref}}
		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			links := w.children[top.ref]
			if top.next == len(links) {
				order = append(order, top.ref)
				stack = stack[:len(stack)-1]
				continue
			}
			to := links[top.next].to
			top.next++
			if !seen[to] {
				seen[to] = true
				stack = append(stack, frame{ref: to})
			}
		}
	}
	return order
}

// reach marks in seen every node that start leads to without passing a marked
// one.
func (w *treeWalk) reach(start Ref, seen map[Ref]bool) {
	seen[start] = true
	queue := []Ref{start}
	for i := 0; i < len(queue); i++ {
		for _, l := range w.children[queue[i]] {
			if !seen[l.to] {
				seen[l.to] = true
				queue = append(queue, l.to)
			}
		}
	}
}

// walk adds the lines of one root in preorder. It keeps its own stack because
// a chain of references can be as long as the input.
func (w *treeWalk) walk(root Ref) {
	type step struct {
		treeLink
		depth int
		last  bool
	}
	stack := []step{{treeLink: treeLink{to: root}}}
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		line := treeLine{depth: s.depth, last: s.last, label: w.names[s.to], reasons: treeReasons(s.reasons)}
		if !w.declared[s.to] {
			line.label += " (not in input)"
		}
		if w.printed[s.to] {
			line.label += " (*)"
			w.repeated = true
			w.lines = append(w.lines, line)
			continue
		}
		w.printed[s.to] = true
		w.lines = append(w.lines, line)

		children := w.children[s.to]
		for i := len(children) - 1; i >= 0; i-- {
			stack = append(stack, step{children[i], s.depth + 1, i == len(children)-1})
		}
	}
}

// countHidden counts the declared nodes that are absent because they have no
// links.
func (w *treeWalk) countHidden(nodes, linked []Node) int {
	isLinked := make(map[Ref]bool, len(linked))
	for _, n := range linked {
		isLinked[n.Ref] = true
	}
	hidden := 0
	for _, n := range nodes {
		if n.Declared && !isLinked[n.Ref] && !w.printed[n.Ref] {
			hidden++
		}
	}
	return hidden
}

func treeReasons(reasons []Reason) string {
	names := make([]string, len(reasons))
	for i, r := range reasons {
		names[i] = printableText(r.Name)
		if r.Optional {
			names[i] += "?"
		}
	}
	return strings.Join(names, ", ")
}

func writeTreeHeader(sb *strings.Builder, g *Graph, title string) {
	declared := 0
	namespaces := make(map[string]bool)
	namespace := ""
	for _, n := range g.Nodes {
		if n.Declared {
			declared++
		}
		if n.Namespace != "" {
			namespaces[n.Namespace] = true
			namespace = n.Namespace
		}
	}

	var lead []string
	if title != "" {
		lead = append(lead, printableText(title))
	}
	switch {
	case len(namespaces) == 1:
		lead = append(lead, "(namespace "+printableText(namespace)+")")
	case len(namespaces) > 1:
		lead = append(lead, fmt.Sprintf("(%d namespaces)", len(namespaces)))
	}
	if len(lead) > 0 {
		sb.WriteString(strings.Join(lead, " ") + " · ")
	}
	fmt.Fprintf(sb, "%s · %s\n", countOf(declared, "resource"), countOf(len(g.Edges), "link"))
}

func countOf(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return strconv.Itoa(n) + " " + noun
}

// printableText writes every rune that strconv.IsPrint rejects, and every byte
// that is not UTF-8, as its Go escape, so that a manifest cannot send control
// sequences to the terminal.
func printableText(s string) string {
	var sb strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&sb, `\x%02x`, s[0])
		case strconv.IsPrint(r):
			sb.WriteString(s[:size])
		default:
			quoted := strconv.QuoteRune(r)
			sb.WriteString(quoted[1 : len(quoted)-1])
		}
		s = s[size:]
	}
	return sb.String()
}

// startTreeSection puts a blank line between a section and the one before it.
func startTreeSection(sb *strings.Builder) {
	if sb.Len() > 0 {
		sb.WriteByte('\n')
	}
}

// writeTreeLines draws the branches and starts the reason column two spaces
// after the widest name line. Widths are counted in runes.
func writeTreeLines(sb *strings.Builder, lines []treeLine) {
	column := 0
	for _, l := range lines {
		column = max(column, l.width()+2)
	}
	padding := strings.Repeat(" ", column)

	// indent holds the trunks of the open ancestors, and ends[d] its length up
	// to depth d.
	var indent []byte
	ends := []int{0}
	for _, l := range lines {
		if l.depth > 0 {
			indent = indent[:ends[l.depth-1]]
			sb.Write(indent)
			branch, trunk := treeBranch, treeTrunk
			if l.last {
				branch, trunk = treeLastBranch, treeGap
			}
			sb.WriteString(branch)
			indent = append(indent, trunk...)
			ends = append(ends[:l.depth], len(indent))
		}
		sb.WriteString(l.label)
		if l.reasons != "" {
			sb.WriteString(padding[:column-l.width()])
			sb.WriteString(l.reasons)
		}
		sb.WriteByte('\n')
	}
}

func writeTreeFooter(sb *strings.Builder, repeated bool, unlinked int) {
	if !repeated && unlinked == 0 {
		return
	}
	startTreeSection(sb)
	if repeated {
		sb.WriteString("(*) shown above\n")
	}
	if unlinked > 0 {
		verbs := "have no links and are"
		if unlinked == 1 {
			verbs = "has no links and is"
		}
		fmt.Fprintf(sb, "%s %s not shown\n", countOf(unlinked, "resource"), verbs)
	}
}
