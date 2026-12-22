// Package check finds references to resources that are not in the input.
package check

import (
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// The values of Skip.Why.
const (
	whyExcluded  = "excluded"
	whyOptional  = "optional"
	whyUnread    = "unread"
	whyExternal  = "external"
	whyAssumed   = "assumed"
	whyAnnotated = "annotated"
	whyBaselined = "baselined"
)

var (
	// whyOrder is the order in which the escapes apply.
	whyOrder = []string{whyExcluded, whyOptional, whyUnread, whyExternal, whyAssumed, whyAnnotated, whyBaselined}

	// builtIn matches what a cluster has without any input declaring it.
	builtIn = mustParsePatterns(
		"ServiceAccount/default",
		"ConfigMap/kube-root-ca.crt",
		"ClusterRole/cluster-admin",
		"ClusterRole/admin",
		"ClusterRole/edit",
		"ClusterRole/view",
		"ClusterRole/system:*",
		"PriorityClass/system-cluster-critical",
		"PriorityClass/system-node-critical",
		"kube-system/Role/extension-apiserver-authentication-reader",
		"kube-system/ConfigMap/extension-apiserver-authentication",
		// The cluster's own default bindings name these, and they often do not exist.
		"kube-system/ServiceAccount/kube-dns",
		"kube-system/ServiceAccount/kube-controller-manager",
		"kube-system/ServiceAccount/leader-election-controller",
		"kube-system/ServiceAccount/kube-scheduler",
	)
)

// Finding is one way in which From depends on To, which is not in the input.
// From and To are IDs, as dependency.Ref.ID writes them.
type Finding struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// Skip is a reference to something not in the input that is not reported as a
// finding. Why names the escape that took it.
type Skip struct {
	Finding
	Why string `json:"why"`
}

// Report is the result of Run. Findings and Skipped have the order of the
// graph's edges, which Build sorts by From, To and Reason.
type Report struct {
	Findings []Finding
	Skipped  []Skip
	// Warnings holds one line for each ignore entry that could not be read.
	Warnings []string
	// Stale counts the baseline entries that no broken reference matches.
	Stale int
}

// Options adjusts Run.
type Options struct {
	// Excluded reports whether the run leaves r out. Nil means nothing is.
	Excluded func(dependency.Ref) bool
	// Read reports whether the run read the objects of a kind. Nil means every
	// kind was read.
	Read func(schema.GroupKind) bool
	// AssumeExists matches targets that exist although the input lacks them.
	AssumeExists []dependency.Pattern
	// Baseline lists findings that are already known.
	Baseline []Finding
}

// candidate is one reason of an edge whose To is not declared.
type candidate struct {
	from, to dependency.Ref
	reason   dependency.Reason
}

func (c candidate) finding() Finding {
	return Finding{From: c.from.ID(), To: c.to.ID(), Reason: c.reason.Name}
}

type checker struct {
	opts     Options
	declared map[dependency.Ref]bool
	// namespaces and clusterKinds say what the input has any of.
	namespaces   map[string]bool
	clusterKinds map[schema.GroupKind]bool
	ignores      map[dependency.Ref][]dependency.Pattern
	baseline     map[Finding]bool
}

// Run reports the references of g to objects that g does not declare. It does
// not modify g.
func Run(g *dependency.Graph, opts Options) Report {
	c := newChecker(g, opts)
	report := Report{Findings: []Finding{}, Skipped: []Skip{}, Warnings: c.readIgnores(g)}

	matched := make(map[Finding]bool)
	for _, x := range c.candidates(g) {
		f := x.finding()
		matched[f] = true
		if why := c.escape(x); why != "" {
			report.Skipped = append(report.Skipped, Skip{Finding: f, Why: why})
			continue
		}
		report.Findings = append(report.Findings, f)
	}
	// Against every candidate, so that an entry which an earlier escape took
	// over is not reported as out of date.
	for _, f := range opts.Baseline {
		if !matched[f] {
			report.Stale++
		}
	}

	return report
}

func newChecker(g *dependency.Graph, opts Options) *checker {
	c := &checker{
		opts:         opts,
		declared:     make(map[dependency.Ref]bool, len(g.Nodes)),
		namespaces:   make(map[string]bool),
		clusterKinds: make(map[schema.GroupKind]bool),
		ignores:      make(map[dependency.Ref][]dependency.Pattern),
		baseline:     make(map[Finding]bool, len(opts.Baseline)),
	}
	for _, n := range g.Nodes {
		if !n.Declared {
			continue
		}
		c.declared[n.Ref] = true
		if n.Namespace == "" {
			c.clusterKinds[n.GroupKind] = true
			continue
		}
		c.namespaces[n.Namespace] = true
	}
	for _, f := range opts.Baseline {
		c.baseline[f] = true
	}
	return c
}

func (c *checker) candidates(g *dependency.Graph) []candidate {
	var found []candidate
	for _, e := range g.Edges {
		if c.declared[e.To] {
			continue
		}
		for _, r := range e.Reasons {
			found = append(found, candidate{from: e.From, to: e.To, reason: r})
		}
	}
	return found
}

// escape returns the name of the first escape that takes x, or "" if none does.
func (c *checker) escape(x candidate) string {
	switch {
	case c.excluded(x.from) || c.excluded(x.to):
		return whyExcluded
	// A volume works without its claim, and may be reserved for one that a
	// StatefulSet creates later.
	case x.reason.Optional || x.reason.Name == "claimRef":
		return whyOptional
	case c.opts.Read != nil && !c.opts.Read(x.to.GroupKind):
		return whyUnread
	case c.external(x.to):
		return whyExternal
	case matchesAny(builtIn, x.to) || matchesAny(c.opts.AssumeExists, x.to):
		return whyAssumed
	case matchesAny(c.ignores[x.from], x.to):
		return whyAnnotated
	case c.baseline[x.finding()]:
		return whyBaselined
	}
	return ""
}

func (c *checker) excluded(r dependency.Ref) bool {
	return c.opts.Excluded != nil && c.opts.Excluded(r)
}

// external reports whether the input has nothing that would suggest it is meant
// to hold r.
func (c *checker) external(r dependency.Ref) bool {
	if r.Namespace == "" {
		return !c.clusterKinds[r.GroupKind]
	}
	return !c.namespaces[r.Namespace]
}

func matchesAny(patterns []dependency.Pattern, r dependency.Ref) bool {
	return slices.ContainsFunc(patterns, func(p dependency.Pattern) bool { return p.Matches(r) })
}

func mustParsePatterns(entries ...string) []dependency.Pattern {
	patterns := make([]dependency.Pattern, len(entries))
	for i, entry := range entries {
		p, err := dependency.ParsePattern(entry)
		if err != nil {
			panic(err)
		}
		patterns[i] = p
	}
	return patterns
}
