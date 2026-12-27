package dependency

import (
	"cmp"
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// reference is a target as the input names it.
type reference struct {
	gk schema.GroupKind
	// namespace is the one written in the reference, else that of source, which is
	// empty if the referring object has none or did not write it.
	namespace string
	name      string
	// looseGroup marks a kind read from the input next to an API group that may
	// be missing or out of date (owners, HPA targets, roleRef, subjects, and
	// typed references that write no group, in a field that has no default, for
	// a kind outside homeGroups).
	looseGroup bool
	// referrer is the object that holds a loose reference.
	referrer Ref
	// clusterWide marks a reference that means a cluster-scoped object.
	clusterWide bool
}

// resolve returns the object that ref means: the declared one in its namespace;
// else the only declared one whose namespace, or ref's, was not written; else
// an undeclared object in ref's namespace. The second rule exists because
// charts often write the namespace on only some objects. With the namespace given,
// which tells where the others are, it applies only to a reference that has no
// namespace at all: one that a cluster-scoped object writes without any. The
// built-in API groups count as one, as they do in an ID. A loose reference may
// also match another group, but never the object that holds it, and not when
// its own group is already ambiguous. Matches in ref's namespace come before
// unwritten ones, and several of the former are ambiguous too.
func (b *builder) resolve(ref reference) Ref {
	// Cluster scope depends on the group, so a missing or old one would give a
	// cluster-scoped kind a namespace.
	if group, ok := clusterGroups[ref.gk.Kind]; ok && ref.looseGroup && BuiltInGroup(ref.gk.Group) {
		ref.gk.Group = group
	}
	to := b.inScope(newRef(ref.gk, cmp.Or(ref.namespace, b.defaultNamespace), ref.name))
	if ref.clusterWide {
		return b.resolveClusterWide(to, ref.looseGroup)
	}
	if b.isDeclared(to) {
		return to
	}
	candidates := b.byName[nameKey{to.Kind, to.Name}]
	// Declared under another built-in group, it has the same ID.
	if slices.ContainsFunc(candidates, func(r Ref) bool { return sameID(r, to) }) {
		return to
	}

	// Under whichever group a declaration wrote the namespace, it is written.
	written := func(r Ref) bool {
		return !b.declared[r] ||
			slices.ContainsFunc(candidates, func(o Ref) bool { return !b.declared[o] && sameID(o, r) })
	}
	unwritten := func(r Ref) bool {
		return to.Namespace != "" && r.Namespace != "" &&
			(ref.namespace == "" || !b.namespaceGiven && !written(r))
	}
	sameNamespace := func(r Ref) bool { return r.Namespace == to.Namespace }
	// A loose reference that writes no group matches every built-in one, but what
	// is in its namespace comes before a match that it has only for that.
	nearby := ref.looseGroup && to.Group == "" &&
		slices.ContainsFunc(candidates, func(r Ref) bool { return r != ref.referrer && sameNamespace(r) })
	sameGroup := func(r Ref) bool {
		return r.Group == to.Group || !nearby && oneGroup(r.Group, to.Group)
	}
	// A reference without a namespace matches every object of its name, so stop at
	// the second one.
	exact := func(r Ref) bool { return sameGroup(r) && unwritten(r) }
	if i := slices.IndexFunc(candidates, exact); i >= 0 {
		first := candidates[i]
		if slices.ContainsFunc(candidates[i+1:], func(r Ref) bool { return exact(r) && !sameID(r, first) }) {
			return to
		}
		return first
	}
	if !ref.looseGroup {
		return to
	}

	others := matching(candidates, func(r Ref) bool { return r != ref.referrer })
	found := matching(others, sameNamespace)
	if len(found) == 0 {
		found = matching(others, unwritten)
	}
	// Without its group a kind that a CRD makes cluster-scoped is not known to
	// be, so to has a namespace that the declared object lacks.
	if len(found) == 0 {
		found = matching(others, func(r Ref) bool { return b.customCluster[r.GroupKind] })
	}
	if len(found) == 1 {
		return found[0]
	}
	return to
}

// resolveClusterWide returns the target of a reference that means a
// cluster-scoped object. The only declared object of to's kind and name is meant
// if its CRD says that it is one, or if it wrote no namespace, because without
// its CRD a custom kind's scope is not known.
func (b *builder) resolveClusterWide(to Ref, looseGroup bool) Ref {
	candidates := matching(b.byName[nameKey{to.Kind, to.Name}], func(r Ref) bool {
		return looseGroup || r.Group == to.Group
	})
	if len(candidates) == 1 && (b.customCluster[candidates[0].GroupKind] || b.declared[candidates[0]]) {
		return candidates[0]
	}
	to.Namespace = ""
	return to
}

// oneGroup reports whether an ID writes the API groups a and b alike.
func oneGroup(a, b string) bool { return a == b || BuiltInGroup(a) && BuiltInGroup(b) }

// sameID reports whether a and b, which have one kind and name, have one ID. It
// compares the fields, so that resolving does not build an ID per candidate.
func sameID(a, b Ref) bool { return a.Namespace == b.Namespace && oneGroup(a.Group, b.Group) }

// matching returns the Refs that fit.
func matching(refs []Ref, fits func(Ref) bool) []Ref {
	return slices.DeleteFunc(slices.Clone(refs), func(r Ref) bool { return !fits(r) })
}
