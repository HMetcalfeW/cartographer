package dependency

import (
	"cmp"
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// reference is a target as the input names it.
type reference struct {
	gk schema.GroupKind
	// namespace is the one written in the reference, else the one the referring
	// object wrote, and empty if neither was written.
	namespace string
	name      string
	// looseGroup marks a kind read from the input next to an API group that may
	// be missing or out of date (owners, HPA targets, roleRef and subjects).
	looseGroup bool
	// referrer is the object that holds a loose reference.
	referrer Ref
}

// resolve returns the object that ref means: the declared one in its namespace;
// else the only declared one whose namespace, or ref's, was not written; else
// an undeclared object in ref's namespace. The second rule exists because
// charts often write the namespace on only some objects. A loose reference may
// also match another group, but never the object that holds it, and not when
// its own group is already ambiguous. Matches in ref's namespace come before
// unwritten ones, and several of the former are ambiguous too.
func (b *builder) resolve(ref reference) Ref {
	// Cluster scope depends on the group, so a missing or old one would give a
	// cluster-scoped kind a namespace.
	if group, ok := clusterGroups[ref.gk.Kind]; ok && ref.looseGroup && BuiltInGroup(ref.gk.Group) {
		ref.gk.Group = group
	}
	to := newRef(ref.gk, cmp.Or(ref.namespace, b.defaultNamespace), ref.name)
	if b.isDeclared(to) {
		return to
	}

	unwritten := func(r Ref) bool {
		return to.Namespace != "" && r.Namespace != "" && (ref.namespace == "" || b.declared[r])
	}
	candidates := b.byName[nameKey{to.Kind, to.Name}]
	exact := matching(candidates, func(r Ref) bool { return r.Group == to.Group && unwritten(r) })
	if len(exact) == 1 {
		return exact[0]
	}
	if len(exact) > 1 || !ref.looseGroup {
		return to
	}

	others := matching(candidates, func(r Ref) bool { return r != ref.referrer })
	sameNamespace := func(r Ref) bool { return r.Namespace == to.Namespace }
	found := matching(others, sameNamespace)
	if len(found) == 0 {
		found = matching(others, unwritten)
	}
	if len(found) == 1 {
		return found[0]
	}
	return to
}

// matching returns the Refs that fit.
func matching(refs []Ref, fits func(Ref) bool) []Ref {
	return slices.DeleteFunc(slices.Clone(refs), func(r Ref) bool { return !fits(r) })
}
