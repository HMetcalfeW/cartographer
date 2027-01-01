// Package dependency builds the dependency graph of Kubernetes objects and
// renders it.
package dependency

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const defaultNamespace = "default"

// Ref identifies one object. It is comparable, so it can be a map key.
// Namespace is empty for cluster-scoped kinds only. The version is left out:
// the same object is served at several versions.
type Ref struct {
	schema.GroupKind
	Namespace string
	Name      string
}

// RefOf returns the Ref of obj. namespace stands in for one that a namespaced
// object omits, as Options.DefaultNamespace does. Unlike Build, it cannot tell
// apart objects that share a generateName, and it knows the scope of built-in
// kinds only, not what a CustomResourceDefinition says.
func RefOf(obj *unstructured.Unstructured, namespace string) Ref {
	if obj == nil {
		return Ref{}
	}
	namespace = cmp.Or(obj.GetNamespace(), namespace, defaultNamespace)
	return newRef(obj.GroupVersionKind().GroupKind(), namespace, obj.GetName())
}

func newRef(gk schema.GroupKind, namespace, name string) Ref {
	if clusterScoped[gk] {
		namespace = ""
	}
	return Ref{GroupKind: gk, Namespace: namespace, Name: name}
}

// String returns the ID. Without it the embedded GroupKind's String would be
// promoted, and a printed Ref would lose its namespace and name.
func (r Ref) String() string { return r.ID() }

// ID is the stable string form of a Ref: "namespace/Kind/name", or
// "Kind/name" for a cluster-scoped kind. A kind outside the built-in API groups
// is written "Kind.group". No two nodes of a graph from Build share an ID.
func (r Ref) ID() string {
	kind := r.Kind
	if !BuiltInGroup(r.Group) {
		kind += "." + r.Group
	}
	if r.Namespace == "" {
		return kind + "/" + r.Name
	}
	return r.Namespace + "/" + kind + "/" + r.Name
}

// BuiltInGroup reports whether group is a Kubernetes API group: the core group,
// one without a dot, or one under k8s.io. It tells a built-in kind from a CRD
// that reuses its name (Calico NetworkPolicy, Knative Service).
func BuiltInGroup(group string) bool {
	return !strings.Contains(group, ".") || strings.HasSuffix(group, ".k8s.io")
}

// Node is one object in a Graph. Declared is false when the object is only
// known because something refers to it. Created is true for such an object when
// something in the input makes it, and false for all of them when the input was
// read from a cluster.
type Node struct {
	Ref
	Declared bool
	Created  bool
}

// LinkClass is what kind of link a Reason is. The zero value is a reference.
type LinkClass int

// The kinds of link. An edge with reasons of differing classes is drawn as the
// lowest class.
const (
	ReferenceLink LinkClass = iota
	SelectorLink
	OwnerLink
)

// Reason is one way an edge's From depends on its To, such as "envFrom".
// Optional is true only if every such reference is marked optional. Creates is
// true when From makes To and no reference of this Name needs it. Class is the
// highest class among the links of this Name. Read Creates and Class rather than
// the Name: a refs file names a reason after its field.
type Reason struct {
	Name     string
	Optional bool
	Creates  bool
	Class    LinkClass
}

// Edge joins two nodes once, however many reasons there are for it.
type Edge struct {
	From, To Ref
	Reasons  []Reason
}

// Graph is a dependency graph. Build sorts Nodes by ID, Edges by From then To,
// and Reasons by Name, and the generators write them in the order held. Nodes
// includes declared objects without edges, and must include both ends of every
// edge.
type Graph struct {
	Nodes []Node
	Edges []Edge
	// objects must be copied to any graph derived from this one.
	objects map[Ref][]*unstructured.Unstructured
	// references must be copied too.
	references map[reasonLink][]map[string]any
	// sure, may and fromCluster must be copied too. sure and may are those of
	// builder.
	sure        map[edgeKey]bool
	may         map[Ref][]Ref
	fromCluster bool
	// roots are the nodes of a neighbourhood, which are drawn with or without
	// an edge.
	roots map[Ref]bool
}

// Object returns the first object in the input that became the node r, or nil
// if r is not declared. Graphs derived from g answer the same.
func (g *Graph) Object(r Ref) *unstructured.Unstructured {
	if objs := g.objects[r]; len(objs) > 0 {
		return objs[0]
	}
	return nil
}

// Objects returns every object in the input that became the node r, in input
// order. There are several when the input declares one more than once.
func (g *Graph) Objects(r Ref) []*unstructured.Unstructured { return g.objects[r] }

// reasonLink is one reason of the edge from from to to.
type reasonLink struct {
	from, to Ref
	reason   string
}

// References returns the mappings in the objects of from that name to for
// reason, in input order: those that hold the name, so a "port" or "sectionName"
// is next to it. Only built-in field rules whose field has a default kind record
// them: selectors, owners, bindings, scale targets and refs files have none, nor
// has the "serviceName" of an old Ingress backend. The caller must not modify
// them.
func (g *Graph) References(from, to Ref, reason string) []map[string]any {
	return g.references[reasonLink{from, to, reason}]
}

// SurelySelects reports whether a selector of from chooses to however every
// "${...}" is filled in. It is true too when no selector links them. Graphs
// derived from g answer the same.
func (g *Graph) SurelySelects(from, to Ref) bool {
	surely, selects := g.sure[edgeKey{from, to}]
	return surely || !selects
}

// MaySelect returns what a selector of from does not link it to as written, and
// may choose once every "${...}" is filled in. Graphs derived from g answer the
// same.
func (g *Graph) MaySelect(from Ref) []Ref { return g.may[from] }

// Connected returns the nodes that the generators draw: those that take part
// in at least one edge, and the roots of a Neighborhood.
func (g *Graph) Connected() []Node {
	drawn := linked(g.Edges)
	maps.Copy(drawn, g.roots)
	return slices.DeleteFunc(slices.Clone(g.Nodes), func(n Node) bool { return !drawn[n.Ref] })
}

// linked returns the ends of edges.
func linked(edges []Edge) map[Ref]bool {
	ends := make(map[Ref]bool, len(edges))
	for _, e := range edges {
		ends[e.From], ends[e.To] = true, true
	}
	return ends
}

func compareRefs(a, b Ref) int { return strings.Compare(a.ID(), b.ID()) }

func (g *Graph) sort() {
	slices.SortFunc(g.Nodes, func(a, b Node) int { return compareRefs(a.Ref, b.Ref) })
	slices.SortFunc(g.Edges, func(a, b Edge) int {
		return cmp.Or(compareRefs(a.From, b.From), compareRefs(a.To, b.To))
	})
	for _, e := range g.Edges {
		slices.SortFunc(e.Reasons, func(a, b Reason) int { return strings.Compare(a.Name, b.Name) })
	}
}
