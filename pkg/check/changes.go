package check

import (
	"cmp"
	"maps"
	"slices"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// Changes returns the references that are broken in after and not in before, and
// those broken in before that after no longer has. before and after are run with
// Options.AsWritten, complete is after run with Options.Complete, and d is what
// Compare found between the two.
//
// A name with a "${...}", which is filled in later, is compared as a plain name
// is, less what check cannot say of it.
func Changes(before, after, complete Report, d dependency.Diff) (broken, fixed []dependency.ReferenceChange) {
	renamed := d.Renamed()
	old, copied, external := underNewNames(before, renamed)
	gone := make(map[string]bool, len(d.RemovedNodes))
	for _, r := range d.RemovedNodes {
		gone[r.ID()] = true
	}
	// What something made and nothing makes now is lost as what is removed is.
	lost := unmadeBy(before, after, renamed)
	maps.Copy(lost, gone)
	now := slices.Concat(after.Findings, removedExternals(after, complete, lost))
	// What either side writes where only a number fits is a number on both.
	numbers := maps.Clone(before.numbers)
	maps.Copy(numbers, after.numbers)
	// A name that before neither writes nor makes was never there to lose, and a
	// port that is asked for by its number needs no declaration.
	now = slices.DeleteFunc(now, func(f Finding) bool {
		name, later := after.laterAsked[f]
		return later && (!before.writes(f, name) || after.orNumber[f] && onlyNumber(name, numbers))
	})
	// What before lists only once was broken in its copies too.
	broken = newlyBroken(slices.Concat(old, copied), external, now, after, before.asked)
	return broken, noLongerBroken(before.judged(renamed), before.asked, after, d.RemovedLinks, gone)
}

// judged returns the findings of r that check reports, which leaves out those
// that a "${...}" keeps it from judging, under the names that renamed gives.
// What check never reported was not fixed.
func (r Report) judged(renamed map[string]string) []Finding {
	var found []Finding
	for _, f := range r.Findings {
		if _, later := r.laterAsked[f]; !later && !r.unsure[f] {
			found = append(found, f.under(renamed))
		}
	}
	return found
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

// underNewNames returns the findings of r, its copies, and those that it skips
// as external, under the names that renamed gives.
func underNewNames(r Report, renamed map[string]string) (findings, copied []Finding, external map[Finding]bool) {
	all := func(found []Finding) []Finding {
		out := make([]Finding, len(found))
		for i, f := range found {
			out[i] = f.under(renamed)
		}
		return out
	}
	external = make(map[Finding]bool)
	for _, s := range r.Skipped {
		if s.Why == whyExternal {
			external[s.under(renamed)] = true
		}
	}
	return all(r.Findings), all(r.copies), external
}

// under is f with the names that renamed gives.
func (f Finding) under(renamed map[string]string) Finding {
	f.From = cmp.Or(renamed[f.From], f.From)
	f.To = cmp.Or(renamed[f.To], f.To)
	return f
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

// removedExternals returns what after skips as external only because the change
// removed the last object of a namespace or of a cluster-scoped kind: the input
// did hold the target, or what made it. Those are the skips that complete
// reports instead.
func removedExternals(after, complete Report, gone map[string]bool) []Finding {
	missing := make(map[Finding]bool, len(complete.Findings))
	for _, f := range complete.Findings {
		missing[f] = true
	}
	var found []Finding
	for _, s := range after.Skipped {
		if gone[s.To] && missing[s.Finding] {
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
