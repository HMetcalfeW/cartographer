package check

import (
	"cmp"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// Changes returns the references that are broken in after and not in before, and
// those broken in before that after no longer has. complete is after run with
// Options.Complete, and d is what Compare found between the two.
func Changes(before, after, complete Report, d dependency.Diff) (broken, fixed []dependency.ReferenceChange) {
	renamed := d.Renamed()
	moved := func(f Finding) Finding {
		f.From = cmp.Or(renamed[f.From], f.From)
		f.To = cmp.Or(renamed[f.To], f.To)
		return f
	}
	old := make([]Finding, len(before.Findings))
	reported := make(map[Finding]bool, len(before.Findings))
	for i, f := range before.Findings {
		old[i] = moved(f)
		reported[old[i]] = true
	}
	// external may exist outside the input. Without it, an unrelated new object
	// would break an untouched reference.
	external := make(map[Finding]bool)
	for _, s := range before.Skipped {
		if s.Why == whyExternal {
			external[moved(s.Finding)] = true
		}
	}
	add := func(f Finding) {
		// A part of what before lacked altogether never worked.
		if !reported[f] && !reported[f.whole()] && !external[f] {
			broken = append(broken, referenceChange(f, after.location(f.From)))
		}
	}

	// A reference that after skips, for any reason, was not fixed.
	remaining := make(map[Finding]bool, len(after.Findings)+len(after.Skipped))
	for _, s := range after.Skipped {
		remaining[s.Finding] = true
	}
	// partly holds the references whose object after has, without a part.
	partly := make(map[Finding]bool)
	for _, f := range after.Findings {
		remaining[f] = true
		if f != f.whole() {
			partly[f.whole()] = true
		}
		add(f)
	}
	for _, f := range removedExternals(after, complete, d.RemovedNodes) {
		add(f)
	}
	for _, f := range old {
		// A part is not fixed while its whole object is missing.
		if !remaining[f] && !remaining[f.whole()] && !partly[f] {
			// Where before declared it may hold something else by now.
			fixed = append(fixed, referenceChange(f, location{}))
		}
	}
	return broken, fixed
}

// removedExternals returns what after skips as external only because the change
// removed the last object of a namespace or of a cluster-scoped kind: the input
// did hold the target. Those are the skips that complete reports instead.
func removedExternals(after, complete Report, removed []dependency.Ref) []Finding {
	gone := make(map[string]bool, len(removed))
	for _, r := range removed {
		gone[r.ID()] = true
	}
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
	f.Key, f.Port, f.Section = "", "", ""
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
