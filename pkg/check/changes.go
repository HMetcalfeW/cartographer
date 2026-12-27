package check

import (
	"cmp"
	"slices"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// Changes returns the references that are broken in after and not in before, and
// those broken in before that after no longer has. complete is after run with
// Options.Complete, and d is what Compare found between the two.
//
// A reference to a name that is filled in later, which after skips, is broken
// when the change removed what had that very name, or what made it.
func Changes(before, after, complete Report, d dependency.Diff) (broken, fixed []dependency.ReferenceChange) {
	renamed := d.Renamed()
	unmade := unmadeBy(before, after, renamed)
	old, copied, unmet, external := underNewNames(before, renamed, unmade)
	gone := make(map[string]bool, len(d.RemovedNodes))
	for _, r := range d.RemovedNodes {
		gone[r.ID()] = true
	}
	now := slices.Concat(after.Findings,
		removedByChange(after, complete, gone, lostPart(before, after, renamed, unmade)))
	// What before lists only once was broken in its copies too, and what it
	// skips for a name that is filled in later was not there either, unless
	// something made it.
	broken = newlyBroken(slices.Concat(old, copied, unmet), external, now, after, before.asked)
	return broken, noLongerBroken(old, before.asked, after, d.RemovedLinks, gone)
}

// unmadeBy returns the IDs of what something in before makes and nothing in after
// does, under the names that renamed gives.
func unmadeBy(before, after Report, renamed map[string]string) map[string]bool {
	unmade := make(map[string]bool)
	for made := range before.made {
		if id := cmp.Or(renamed[made], made); !after.made[id] {
			unmade[id] = true
		}
	}
	return unmade
}

// underNewNames returns the findings of r, its copies, those that it skips for a
// name that is filled in later, and those that it skips as external, under the
// names that renamed gives. A skip for such a name is left out when r had its
// target made and unmade holds that.
func underNewNames(
	r Report, renamed map[string]string, unmade map[string]bool,
) (findings, copied, unmet []Finding, external map[Finding]bool) {
	all := func(found []Finding) []Finding {
		out := make([]Finding, len(found))
		for i, f := range found {
			out[i] = f.under(renamed)
		}
		return out
	}
	external = make(map[Finding]bool)
	for _, s := range r.Skipped {
		switch s.Why {
		case whyExternal:
			external[s.under(renamed)] = true
		case whyPlaceholder:
			// A renamed target that was made is not what has its new name already.
			if f := s.under(renamed); !r.made[s.To] || !unmade[f.To] {
				unmet = append(unmet, f)
			}
		}
	}
	return all(r.Findings), all(r.copies), unmet, external
}

// under is f with the names that renamed gives.
func (f Finding) under(renamed map[string]string) Finding {
	f.From = cmp.Or(renamed[f.From], f.From)
	f.To = cmp.Or(renamed[f.To], f.To)
	return f
}

// lostPart returns a function that reports whether the change took away what had
// the very name that f asks for: before found that name for this reference, the
// object that f names declared it and no longer does, or unmade holds that
// object.
func lostPart(before, after Report, renamed map[string]string, unmade map[string]bool) func(Finding) bool {
	met := make(map[Finding]bool, len(before.met))
	for f := range before.met {
		met[f.under(renamed).subject()] = true
	}
	dropped := make(map[partName]bool)
	for n := range before.namesLater {
		n.object = cmp.Or(renamed[n.object], n.object)
		if !after.namesLater[n] {
			dropped[n] = true
		}
	}
	return func(f Finding) bool {
		return unmade[f.To] || wasMet(met, f, after.asked) || dropped[partName{f.To, f.partValue()}]
	}
}

// wasMet reports whether met holds f, under a protocol that f may speak of.
// asked is that of the report of f.
func wasMet(met map[Finding]bool, f Finding, asked map[targetPortName][]string) bool {
	s := f.subject()
	protocols := []string{s.Protocol, ""}
	if s.Protocol == "" {
		protocols = append(protocols, asked[targetPortName{service: f.From, name: f.Port}]...)
	}
	return slices.ContainsFunc(protocols, func(p string) bool { return met[s.withProtocol(p)] })
}

// newlyBroken returns what of now was neither broken before, as old, nor
// external then. after says where each is, and before is the asked of the report
// of old.
func newlyBroken(
	old []Finding, external map[Finding]bool, now []Finding, after Report, before map[targetPortName][]string,
) []dependency.ReferenceChange {
	reported := make(map[Finding]bool, len(old))
	for _, f := range old {
		reported[f.subject()] = true
	}
	var broken []dependency.ReferenceChange
	for _, f := range now {
		// A part of what before lacked altogether never worked. external may
		// exist outside the input, and without this an unrelated new object would
		// break an untouched reference.
		if !covers(reported, f, after.asked, before) && !reported[f.whole()] && !external[f] {
			broken = append(broken, referenceChange(f, after.location(f.From)))
		}
	}
	return broken
}

// noLongerBroken returns those of old that are fixed in after. asked is that of
// the report of old. unlinked holds the links that the change removed, and gone
// the objects.
func noLongerBroken(
	old []Finding, asked map[targetPortName][]string, after Report, unlinked []dependency.Link, gone map[string]bool,
) []dependency.ReferenceChange {
	// A reference that after skips, for any reason, was not fixed.
	remaining := make(map[Finding]bool, len(after.Findings)+len(after.Skipped))
	// partly holds the references whose object after has, without a part.
	partly := make(map[Finding]bool)
	remains := func(f Finding) {
		remaining[f.subject()] = true
		if f != f.whole() {
			partly[f.whole()] = true
		}
	}
	for _, s := range after.Skipped {
		remains(s.Finding)
	}
	for _, f := range slices.Concat(after.Findings, after.copies) {
		remains(f)
	}
	// A link has the form of a finding about a whole object.
	removed := make(map[Finding]bool, len(unlinked))
	for _, l := range unlinked {
		removed[Finding{From: l.From.ID(), To: l.To.ID(), Reason: l.Reason}] = true
	}
	var fixed []dependency.ReferenceChange
	for _, f := range old {
		// Nothing says that what a selector no longer leads to has the port now.
		unselected := f.bySelector() && removed[f.whole()] && !gone[f.From]
		// A part is not fixed while its whole object is missing.
		if !unselected && !covers(remaining, f, asked, after.asked) && !remaining[f.whole()] && !partly[f] {
			// Where before declared it may hold something else by now.
			fixed = append(fixed, referenceChange(f, location{}))
		}
	}
	return fixed
}

// removedByChange returns what after skips although the change broke it: the
// input did hold the target, which the change removed or stopped making, or lost
// the part. after may take such a target for external, when the change removed
// the last object of a namespace or of a cluster-scoped kind, and skips a name
// that is filled in later. complete does neither, and reports those.
func removedByChange(after, complete Report, gone map[string]bool, lost func(Finding) bool) []Finding {
	missing := make(map[Finding]bool, len(complete.Findings))
	for _, f := range complete.Findings {
		missing[f] = true
	}
	var found []Finding
	for _, s := range after.Skipped {
		if missing[s.Finding] && (gone[s.To] || lost(s.Finding)) {
			found = append(found, s.Finding)
		}
	}
	return found
}

// whole is f without the part that it names: the finding that To is missing.
func (f Finding) whole() Finding {
	f.Key, f.Port, f.Protocol, f.Section = "", "", "", ""
	return f
}

// bySelector reports whether f is about a port that a selector leads to.
func (f Finding) bySelector() bool { return f.Reason == reasonSelector && f.Port != "" }

// subject is what two findings are compared by. check reports a port that a
// selector leads to only when nothing selected has it, so To is just the object
// that the message names.
func (f Finding) subject() Finding {
	if f.bySelector() {
		f.To = ""
	}
	return f
}

// covers reports whether what f says is broken is all among the subjects of
// found. A finding without a protocol says so of every protocol that the asked
// of its own report lists for its port, where "" may be any of them. So one of
// found covers only those that foundAsked lists, and those of found with a
// protocol cover f only when none that asked lists is left out.
func covers(found map[Finding]bool, f Finding, asked, foundAsked map[targetPortName][]string) bool {
	s := f.subject()
	if found[s] {
		return true
	}
	name := targetPortName{service: f.From, name: f.Port}
	if f.Protocol != "" {
		others := foundAsked[name]
		return found[s.withProtocol("")] && (slices.Contains(others, f.Protocol) || slices.Contains(others, ""))
	}
	protocols := asked[name]
	missed := func(protocol string) bool { return !found[s.withProtocol(protocol)] }
	return len(protocols) > 0 && !slices.ContainsFunc(protocols, missed)
}

func (f Finding) withProtocol(protocol string) Finding {
	f.Protocol = protocol
	return f
}

func referenceChange(f Finding, at location) dependency.ReferenceChange {
	return dependency.ReferenceChange{
		Reference: f.reference(),
		Problem:   f.problem(),
		Location:  at.String(),
		JSON:      locatedFinding{f, at},
	}
}
