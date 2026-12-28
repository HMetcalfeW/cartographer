package dependency

import "slices"

// Without returns a copy of g without the nodes that drop accepts and every
// edge that touches one. An undeclared node that this leaves without an edge
// goes too, because nothing refers to it any more.
func (g *Graph) Without(drop func(Node) bool) *Graph {
	sub := g.subgraph(func(n Node) bool { return !drop(n) })
	before, after := linked(g.Edges), linked(sub.Edges)
	sub.Nodes = slices.DeleteFunc(sub.Nodes, func(n Node) bool {
		return !n.Declared && before[n.Ref] && !after[n.Ref]
	})
	return sub
}

// Neighborhood returns the part of g around roots: what they depend on and what
// depends on them, up to depth edges away, with every edge of g between those
// nodes. Connected returns the roots of the result even without an edge. A root
// that is not in g is ignored.
func (g *Graph) Neighborhood(roots []Ref, depth int) *Graph {
	forward, backward := make(map[Ref][]Ref), make(map[Ref][]Ref)
	for _, e := range g.Edges {
		forward[e.From] = append(forward[e.From], e.To)
		backward[e.To] = append(backward[e.To], e.From)
	}

	// Walking both directions at once would reach every sibling that shares a
	// ConfigMap with a root.
	ahead, behind := within(roots, forward, depth), within(roots, backward, depth)
	sub := g.subgraph(func(n Node) bool { return ahead[n.Ref] || behind[n.Ref] })
	sub.roots = within(roots, nil, 0)
	return sub
}

// within returns start and every Ref at most depth steps of next away from it.
func within(start []Ref, next map[Ref][]Ref, depth int) map[Ref]bool {
	seen := make(map[Ref]bool, len(start))
	for _, r := range start {
		seen[r] = true
	}
	frontier := start
	for step := 0; step < depth && len(frontier) > 0; step++ {
		var reached []Ref
		for _, from := range frontier {
			for _, to := range next[from] {
				if !seen[to] {
					seen[to] = true
					reached = append(reached, to)
				}
			}
		}
		frontier = reached
	}
	return seen
}

// subgraph returns the nodes of g that keep accepts and the edges between them,
// both in the order g holds them.
func (g *Graph) subgraph(keep func(Node) bool) *Graph {
	sub := &Graph{Nodes: []Node{}, Edges: []Edge{}, objects: g.objects, references: g.references, roots: g.roots,
		sure: g.sure, may: g.may, fromCluster: g.fromCluster}
	kept := make(map[Ref]bool, len(g.Nodes))
	for _, n := range g.Nodes {
		if keep(n) {
			kept[n.Ref] = true
			sub.Nodes = append(sub.Nodes, n)
		}
	}
	for _, e := range g.Edges {
		if kept[e.From] && kept[e.To] {
			sub.Edges = append(sub.Edges, e)
		}
	}
	return sub
}

// Path returns the shortest chain of edges from from to to, following edge
// direction. Of equally short chains it returns the first found when edges are
// visited in graph order. It returns nil when there is none, and an empty
// non-nil slice when from == to.
func (g *Graph) Path(from, to Ref) []Edge {
	if from == to {
		return []Edge{}
	}
	out := make(map[Ref][]Edge)
	for _, e := range g.Edges {
		out[e.From] = append(out[e.From], e)
	}

	// via holds the edge by which each Ref was first reached.
	via := make(map[Ref]Edge)
	queue := []Ref{from}
	for i := 0; i < len(queue); i++ {
		for _, e := range out[queue[i]] {
			if _, seen := via[e.To]; seen || e.To == from {
				continue
			}
			via[e.To] = e
			if e.To == to {
				return chain(via, from, to)
			}
			queue = append(queue, e.To)
		}
	}
	return nil
}

// chain follows via back from to until from.
func chain(via map[Ref]Edge, from, to Ref) []Edge {
	var edges []Edge
	for r := to; r != from; r = via[r].From {
		edges = append(edges, via[r])
	}
	slices.Reverse(edges)
	return edges
}
