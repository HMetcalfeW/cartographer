package check

import (
	"cmp"
	"strings"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// Changes returns the references that are broken in after and not in before, and
// those broken in before that after no longer has, each in the order of the
// report that it is from. renamed maps the ID of each resource of before that
// after has under another one.
func Changes(before, after Report, renamed map[string]string) (broken, fixed []dependency.ReferenceChange) {
	moved := func(f Finding) Finding {
		f.From = cmp.Or(renamed[f.From], f.From)
		f.To = cmp.Or(renamed[f.To], f.To)
		return f
	}
	old := make([]Finding, len(before.Findings))
	// known was broken already, or may exist outside the input. Without the
	// second, an unrelated new object would break an untouched reference.
	known := make(map[Finding]bool, len(before.Findings))
	for i, f := range before.Findings {
		old[i] = moved(f)
		known[old[i]] = true
	}
	for _, s := range before.Skipped {
		if s.Why == whyExternal {
			known[moved(s.Finding)] = true
		}
	}

	// A reference that after skips, for any reason, was not fixed.
	remaining := make(map[Finding]bool, len(after.Findings)+len(after.Skipped))
	for _, s := range after.Skipped {
		remaining[s.Finding] = true
	}
	for _, f := range after.Findings {
		remaining[f] = true
		if !known[f] {
			broken = append(broken, referenceChange(f, after.location(f.From)))
		}
	}
	for _, f := range old {
		if !remaining[f] {
			// Where before declared it may hold something else by now.
			fixed = append(fixed, referenceChange(f, location{}))
		}
	}
	return broken, fixed
}

func referenceChange(f Finding, at location) dependency.ReferenceChange {
	// No ID and no reason holds ": ", so the first one begins the problem.
	reference, problem, _ := strings.Cut(f.message(), ": ")
	return dependency.ReferenceChange{
		Reference: reference,
		Problem:   problem,
		Location:  at.String(),
		JSON:      locatedFinding{f, at},
	}
}
