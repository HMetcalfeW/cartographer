package dependency

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Options adjusts Build.
type Options struct {
	// DefaultNamespace is given to namespaced objects that omit
	// metadata.namespace, as kubectl apply -n does. Empty means "default".
	DefaultNamespace string
	// NamespaceGiven says that the user named DefaultNamespace, as with -n, so
	// an object that omits its namespace is known to be in it. No reference or
	// selector is then guessed across namespaces, except a reference that a
	// cluster-scoped object writes without one, which this says nothing about.
	NamespaceGiven bool
	// Rules are applied after the built-in ones. LoadRules returns them.
	Rules []Rule
	// ScopeFrom holds further objects whose CustomResourceDefinitions say which
	// kinds are cluster-scoped, as those of objs do. They are not drawn.
	ScopeFrom []*unstructured.Unstructured
	// ClusterScoped holds kinds that have no namespace, besides those that a
	// CustomResourceDefinition names, as an API server says of its own.
	ClusterScoped []schema.GroupKind
	// FromCluster says that objects were read from a cluster, where what is not
	// among them does not exist, whatever was meant to make it. No Node is then
	// Created, and no "${...}" is filled in later.
	FromCluster bool
}

type builder struct {
	defaultNamespace string
	namespaceGiven   bool
	rules            []Rule
	// customCluster holds the kinds that a CRD or Options.ClusterScoped says are
	// cluster-scoped.
	customCluster map[schema.GroupKind]bool
	// declared holds the objects in the input. The value is true when no
	// declaration of the object wrote its namespace.
	declared     map[Ref]bool
	declarations []declaration // in input order
	// byRef holds the declarations of each object, written the answers of
	// anyWrites, and volumeClasses the storage classes of the declared
	// PersistentVolumes.
	byRef         map[Ref][]*unstructured.Unstructured
	written       map[refField]bool
	volumeClasses map[string]bool
	generated     map[string]int    // objects seen per generateName prefix
	byName        map[nameKey][]Ref // declared, whatever the API group and namespace
	targets       []selectorTarget
	edges         map[edgeKey][]Reason
	// sure holds the links that selectors make. The value is false when each is
	// in doubt until a "${...}" is filled in.
	sure map[edgeKey]bool
	// may holds what a selector does not link as written, and may choose once a
	// "${...}" is filled in.
	may map[Ref][]Ref
	// pieces holds what piecesOf has worked out, by value.
	pieces   map[string][]string
	mentions []mention // in input order
	// made holds what a maker makes, which edges cannot say once a reference of
	// the same name has joined the maker's link.
	made        map[Ref]bool
	fromCluster bool
	// builtIn holds the links of the built-in references, each with whether one
	// of its reasons is required. The rules of refs files mostly do not repeat
	// them.
	builtIn map[idPair]bool
	// byKind holds what rulesFor has worked out, by the kind of the source.
	byKind map[schema.GroupKind][]rule
}

// idPair is a link by the IDs of its ends, which are what tell nodes apart.
type idPair struct{ from, to string }

type declaration struct {
	ref Ref
	obj *unstructured.Unstructured
}

type nameKey struct{ kind, name string }

// refField is a field of one object.
type refField struct {
	ref   Ref
	field string
}

type edgeKey struct{ from, to Ref }

// mention is a mapping that names the target of a link.
type mention struct {
	link   reasonLink
	holder map[string]any
}

// source is an object whose references are being read.
type source struct {
	ref Ref
	// namespace is the one the input wrote, or with Options.NamespaceGiven the one
	// the object is in. It is empty for a cluster-scoped kind.
	namespace string
}

// Build returns the dependency graph of objs, which it does not modify. Objects
// that have one Ref become one node, except that later objects sharing a
// generateName are named "<prefix>*(2)", "(3)" and so on.
func Build(objs []*unstructured.Unstructured, opts Options) *Graph {
	b := newBuilder(opts)
	b.customCluster = clusterScopedByCRD(objs, opts.ScopeFrom)
	for _, gk := range opts.ClusterScoped {
		b.customCluster[gk] = true
	}
	sources := make([]source, len(objs))
	for i, obj := range objs {
		sources[i] = b.declare(obj)
	}
	for i, obj := range objs {
		b.addTarget(sources[i].ref, obj)
	}
	for i, obj := range objs {
		b.addReferences(sources[i], obj)
	}
	// Taken after every object, because two of them may be one node, and before
	// any other kind of link.
	b.builtIn = b.links()
	for i, obj := range objs {
		b.addOwners(sources[i], obj)
		b.addFileReferences(sources[i], obj)
		b.addSelectorEdges(sources[i], obj)
	}
	// Last, because it takes the claims that the links above refer to.
	b.addStatefulSetClaims()

	return b.graph()
}

func newBuilder(opts Options) *builder {
	return &builder{
		defaultNamespace: cmp.Or(opts.DefaultNamespace, defaultNamespace),
		namespaceGiven:   opts.NamespaceGiven,
		rules:            opts.Rules,
		declared:         make(map[Ref]bool),
		byRef:            make(map[Ref][]*unstructured.Unstructured),
		written:          make(map[refField]bool),
		volumeClasses:    make(map[string]bool),
		generated:        make(map[string]int),
		byName:           make(map[nameKey][]Ref),
		edges:            make(map[edgeKey][]Reason),
		made:             make(map[Ref]bool),
		sure:             make(map[edgeKey]bool),
		may:              make(map[Ref][]Ref),
		fromCluster:      opts.FromCluster,
		byKind:           make(map[schema.GroupKind][]rule),
	}
}

func (b *builder) declare(obj *unstructured.Unstructured) source {
	r := b.inScope(RefOf(obj, b.defaultNamespace))
	// "*" is not valid in a real name, so this one is a generateName prefix and
	// each object that has it is a different one.
	if strings.HasSuffix(r.Name, "*") {
		b.generated[r.ID()]++
		if n := b.generated[r.ID()]; n > 1 {
			r.Name = fmt.Sprintf("%s(%d)", r.Name, n)
		}
	}

	b.declarations = append(b.declarations, declaration{r, obj})
	b.byRef[r] = append(b.byRef[r], obj)
	if r.GroupKind == pvKind {
		b.volumeClasses[text(obj.Object, "spec", "storageClassName")] = true
	}

	src := source{ref: r}
	switch {
	case b.namespaceGiven:
		src.namespace = r.Namespace
	case r.Namespace != "":
		src.namespace = obj.GetNamespace()
	}

	previous, seen := b.declared[r]
	if !seen {
		key := nameKey{r.Kind, r.Name}
		b.byName[key] = append(b.byName[key], r)
	}
	b.declared[r] = unwritten(r, obj) && (!seen || previous)
	return src
}

// inScope drops the namespace of r if a CRD says that its kind has none. RefOf
// and newRef have done so for the built-in kinds.
func (b *builder) inScope(r Ref) Ref {
	if b.customCluster[r.GroupKind] {
		r.Namespace = ""
	}
	return r
}

func (b *builder) isDeclared(r Ref) bool {
	_, ok := b.declared[r]
	return ok
}

func (b *builder) link(from, to Ref, reason Reason) {
	k := edgeKey{from, to}
	b.edges[k] = addReason(b.edges[k], reason)
	if reason.Creates {
		b.made[to] = true
	}
}

// links returns the pairs that the references so far link, each with whether one
// of them is required. What a maker makes is no reference.
func (b *builder) links() map[idPair]bool {
	pairs := make(map[idPair]bool, len(b.edges))
	for k, reasons := range b.edges {
		pair := idPair{k.from.ID(), k.to.ID()}
		for _, r := range reasons {
			if !r.Creates {
				pairs[pair] = pairs[pair] || !r.Optional
			}
		}
	}
	return pairs
}

// addReason merges reasons of one name. One required use makes it required, and
// one reference makes it a reference rather than a maker's link. The merged
// reason takes the higher class, so that a rule of a refs file cannot turn a
// selector or owner link into a plain reference.
func addReason(reasons []Reason, reason Reason) []Reason {
	for i, r := range reasons {
		if r.Name == reason.Name {
			reasons[i].Optional = r.Optional && reason.Optional
			reasons[i].Creates = r.Creates && reason.Creates
			reasons[i].Class = max(r.Class, reason.Class)
			return reasons
		}
	}
	return append(reasons, reason)
}

func (b *builder) graph() *Graph {
	nodes := b.nodes()
	one := onePerID(nodes)

	edges := make(map[edgeKey][]Reason, len(b.edges))
	for k, reasons := range b.edges {
		merged := edgeKey{one[k.from], one[k.to]}
		for _, r := range reasons {
			edges[merged] = addReason(edges[merged], r)
		}
	}

	declared := make(map[Ref]bool, len(nodes))
	for r, isDeclared := range nodes {
		declared[one[r]] = declared[one[r]] || isDeclared
	}

	made := make(map[Ref]bool, len(b.made))
	for r := range b.made {
		made[one[r]] = !b.fromCluster
	}

	g := &Graph{Nodes: make([]Node, 0, len(declared)), Edges: make([]Edge, 0, len(edges))}
	for r, isDeclared := range declared {
		g.Nodes = append(g.Nodes, Node{Ref: r, Declared: isDeclared, Created: !isDeclared && made[r]})
	}
	for k, reasons := range edges {
		g.Edges = append(g.Edges, Edge{From: k.from, To: k.to, Reasons: reasons})
	}
	g.objects = b.objectsByNode(one)
	g.references = b.referencesByLink(one)
	g.sure, g.may, g.fromCluster = b.sureByLink(one), b.mayByNode(one), b.fromCluster
	g.sort()
	return g
}

// objectsByNode maps each declared node to the objects that became it, in input
// order. one is the result of onePerID.
func (b *builder) objectsByNode(one map[Ref]Ref) map[Ref][]*unstructured.Unstructured {
	objects := make(map[Ref][]*unstructured.Unstructured, len(b.declared))
	for _, d := range b.declarations {
		node := one[d.ref]
		objects[node] = append(objects[node], d.obj)
	}
	return objects
}

// sureByLink keys sure by the nodes that the ends of each link became.
func (b *builder) sureByLink(one map[Ref]Ref) map[edgeKey]bool {
	sure := make(map[edgeKey]bool, len(b.sure))
	for k, surely := range b.sure {
		merged := edgeKey{one[k.from], one[k.to]}
		sure[merged] = sure[merged] || surely
	}
	return sure
}

// mayByNode keys may by the nodes that the ends became.
func (b *builder) mayByNode(one map[Ref]Ref) map[Ref][]Ref {
	may := make(map[Ref][]Ref, len(b.may))
	for from, targets := range b.may {
		for _, to := range targets {
			may[one[from]] = append(may[one[from]], one[to])
		}
	}
	return may
}

// referencesByLink keys the mentions by the nodes that their ends became.
func (b *builder) referencesByLink(one map[Ref]Ref) map[reasonLink][]map[string]any {
	references := make(map[reasonLink][]map[string]any, len(b.mentions))
	for _, m := range b.mentions {
		k := reasonLink{one[m.link.from], one[m.link.to], m.link.reason}
		references[k] = append(references[k], m.holder)
	}
	return references
}

// nodes returns every object to put in the graph, and whether it is declared.
func (b *builder) nodes() map[Ref]bool {
	nodes := make(map[Ref]bool, len(b.declared))
	for r := range b.declared {
		nodes[r] = true
	}
	for k := range b.edges {
		for _, r := range []Ref{k.from, k.to} {
			// Declared objects are in the map already.
			if _, ok := nodes[r]; !ok {
				nodes[r] = false
			}
		}
	}
	return nodes
}

// onePerID maps each Ref to the one that stands for its ID. An ID leaves out a
// built-in API group, so a reference that omits the group or gives an older one
// would otherwise add a second node under the same ID.
func onePerID(nodes map[Ref]bool) map[Ref]Ref {
	// Declared first, then those that name a group.
	rank := func(r Ref) int {
		n := 0
		if !nodes[r] {
			n += 2
		}
		if r.Group == "" {
			n++
		}
		return n
	}
	preferred := slices.SortedFunc(maps.Keys(nodes), func(a, b Ref) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Group, b.Group))
	})

	byID := make(map[string]Ref, len(preferred))
	one := make(map[Ref]Ref, len(preferred))
	for _, r := range preferred {
		id := r.ID()
		if _, ok := byID[id]; !ok {
			byID[id] = r
		}
		one[r] = byID[id]
	}
	return one
}
