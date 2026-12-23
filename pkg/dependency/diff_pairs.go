package dependency

import (
	"cmp"
	"regexp"
	"slices"
)

var (
	// hashedName is a name that a Kustomize generator made: the base, then ten
	// characters of the alphabet of its hasher.
	hashedName = regexp.MustCompile(`^(.+)-[2456789bcdfghkmt]{10}$`)
)

// hashedBase is what two names of one generated object share.
type hashedBase struct{ kind, namespace, base string }

// Renamed maps the old ID of each resource that Compare paired to its new ID.
func (d Diff) Renamed() map[string]string {
	renamed := make(map[string]string)
	for _, n := range d.ChangedNodes {
		if n.Was != (Ref{}) {
			renamed[n.Was.ID()] = n.ID()
		}
	}
	return renamed
}

// hashedByBase groups the refs that have a hashed name. Only core ConfigMaps and
// Secrets count, because Kustomize hashes no other kind.
func hashedByBase(refs []Ref) map[hashedBase][]Ref {
	byBase := make(map[hashedBase][]Ref)
	for _, r := range refs {
		if r.GroupKind != configMapKind && r.GroupKind != secretKind {
			continue
		}
		if m := hashedName.FindStringSubmatch(r.Name); m != nil {
			key := hashedBase{r.Kind, r.Namespace, m[1]}
			byBase[key] = append(byBase[key], r)
		}
	}
	return byBase
}

// pairHashed takes each renamed resource out of the added and removed ones, and
// the links that differ by its old name only out of the links. newLinks are
// those of the new graph. It returns the old Ref of each pair by the new one.
func (d *Diff) pairHashed(newLinks map[linkID]Link) map[Ref]Ref {
	named := make(map[string]bool, len(newLinks))
	for id := range newLinks {
		named[id.to] = true
	}

	was := make(map[Ref]Ref)
	renamed := make(map[string]string)
	added := hashedByBase(d.AddedNodes)
	for base, removed := range hashedByBase(d.RemovedNodes) {
		// With more than one on a side, nothing says which became which.
		// A link to the old name is a broken reference, which a rename would hide.
		if len(removed) == 1 && len(added[base]) == 1 && !named[removed[0].ID()] {
			was[added[base][0]] = removed[0]
			renamed[removed[0].ID()] = added[base][0].ID()
		}
	}

	d.AddedNodes = slices.DeleteFunc(d.AddedNodes, func(r Ref) bool {
		_, paired := was[r]
		return paired
	})
	d.RemovedNodes = slices.DeleteFunc(d.RemovedNodes, func(r Ref) bool {
		_, paired := renamed[r.ID()]
		return paired
	})
	d.cancelRenamedLinks(renamed)
	return was
}

// cancelRenamedLinks drops each removed link and added link that are equal once
// the old ID is replaced by the new one.
func (d *Diff) cancelRenamedLinks(renamed map[string]string) {
	added := make(map[linkID]bool, len(d.AddedLinks))
	for _, l := range d.AddedLinks {
		added[linkID{l.From.ID(), l.To.ID(), l.Reason}] = true
	}

	cancelled := make(map[linkID]bool)
	d.RemovedLinks = slices.DeleteFunc(d.RemovedLinks, func(l Link) bool {
		from, to := l.From.ID(), l.To.ID()
		id := linkID{cmp.Or(renamed[from], from), cmp.Or(renamed[to], to), l.Reason}
		// A link without a renamed end keeps its ID, which no added link has.
		cancelled[id] = added[id]
		return added[id]
	})
	d.AddedLinks = slices.DeleteFunc(d.AddedLinks, func(l Link) bool {
		return cancelled[linkID{l.From.ID(), l.To.ID(), l.Reason}]
	})
}
