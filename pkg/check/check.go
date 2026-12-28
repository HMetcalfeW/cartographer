// Package check finds references to resources that are not in the input.
package check

import (
	"cmp"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

// The values of Skip.Why.
const (
	whyExcluded    = "excluded"
	whyOptional    = "optional"
	whyPlaceholder = "placeholder"
	whyUnread      = "unread"
	whyExternal    = "external"
	whyCreated     = "created"
	whyAssumed     = "assumed"
	whyAnnotated   = "annotated"
	whyBaselined   = "baselined"
)

// optInRule is a rule that runs only when Options turn it on. What it finds is a
// warning, and not a break.
type optInRule struct {
	reason, problem, singular, plural string
	enabled                           func(Options) bool
}

var (
	// optInRules has the order of the summary.
	optInRules = []optInRule{
		{reasonUnpinnedImage, "image has no fixed tag or digest", "unpinned image", "unpinned images",
			func(o Options) bool { return o.Images }},
		{reasonEmptySelector, "selects no pods in the input", "empty selector", "empty selectors",
			func(o Options) bool { return o.Selectors }},
	}

	persistentVolumeKind = schema.GroupKind{Kind: "PersistentVolume"}
	claimKind            = schema.GroupKind{Kind: "PersistentVolumeClaim"}
	crdKind              = schema.GroupKind{Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition"}

	// clusterScopedCustom are kinds that have no namespace and come with a CRD,
	// though their groups end in ".k8s.io" as built-in groups do. Another kind of
	// such a group is taken for a namespaced one, as most are.
	clusterScopedCustom = map[schema.GroupKind]bool{
		{Group: "snapshot.storage.k8s.io", Kind: "VolumeSnapshotClass"}:             true,
		{Group: "snapshot.storage.k8s.io", Kind: "VolumeSnapshotContent"}:           true,
		{Group: "groupsnapshot.storage.k8s.io", Kind: "VolumeGroupSnapshotClass"}:   true,
		{Group: "groupsnapshot.storage.k8s.io", Kind: "VolumeGroupSnapshotContent"}: true,
		{Group: "policy.networking.k8s.io", Kind: "AdminNetworkPolicy"}:             true,
		{Group: "policy.networking.k8s.io", Kind: "BaselineAdminNetworkPolicy"}:     true,
		{Group: "policy.networking.k8s.io", Kind: "ClusterNetworkPolicy"}:           true,
		{Group: "objectstorage.k8s.io", Kind: "Bucket"}:                             true,
		{Group: "objectstorage.k8s.io", Kind: "BucketClass"}:                        true,
		{Group: "objectstorage.k8s.io", Kind: "BucketAccessClass"}:                  true,
		{Group: "populator.storage.k8s.io", Kind: "VolumePopulator"}:                true,
		{Group: "metacontroller.k8s.io", Kind: "CompositeController"}:               true,
		{Group: "metacontroller.k8s.io", Kind: "DecoratorController"}:               true,
		{Group: "cbt.storage.k8s.io", Kind: "SnapshotMetadataService"}:              true,
		{Group: "topology.node.k8s.io", Kind: "NodeResourceTopology"}:               true,
		{Group: "windows.k8s.io", Kind: "GMSACredentialSpec"}:                       true,
		{Group: "migration.k8s.io", Kind: "StorageVersionMigration"}:                true,
		{Group: "migration.k8s.io", Kind: "StorageState"}:                           true,
	}

	// whyOrder is the order in which the escapes apply.
	whyOrder = []string{
		whyExcluded, whyOptional, whyPlaceholder, whyUnread, whyExternal, whyCreated, whyAssumed, whyAnnotated,
		whyBaselined,
	}

	// podKinds are the built-in kinds with pods that a cluster read asks for.
	// ReplicationController is not one of them: it is never listed, and its
	// pods are read as Pods.
	podKinds = []schema.GroupKind{
		{Kind: "Pod"},
		{Group: "apps", Kind: "Deployment"},
		{Group: "apps", Kind: "StatefulSet"},
		{Group: "apps", Kind: "DaemonSet"},
		{Group: "apps", Kind: "ReplicaSet"},
		{Group: "batch", Kind: "Job"},
		{Group: "batch", Kind: "CronJob"},
	}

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
		// The API server makes it, to be reached from inside the cluster.
		"default/Service/kubernetes",
		"kube-system/Role/extension-apiserver-authentication-reader",
		"kube-system/ConfigMap/extension-apiserver-authentication",
		// The cluster's own default bindings name these, and they often do not exist.
		"kube-system/ServiceAccount/kube-dns",
		"kube-system/ServiceAccount/kube-controller-manager",
		"kube-system/ServiceAccount/leader-election-controller",
		"kube-system/ServiceAccount/kube-scheduler",
		// The controller manager makes this one.
		"kube-system/ServiceAccount/horizontal-pod-autoscaler",
		// The Flux Operator makes it from the "sync" settings of its instance.
		"flux-system/GitRepository/flux-system",
	)
)

// Finding is one way in which From depends on To, which is not in the input.
// From and To are IDs, as dependency.Ref.ID writes them. When Key, Port or
// Section is set, To is in the input and lacks that key, port or listener. With
// Protocol, a selected pod has the name of the port, but not under it. A port
// that a probe or lifecycle hook names has one workload as From and To, and its
// container lacks it. For the reason "unpinnedImage", To is instead an
// image of From, as written, and for "emptySelector" the selector of From.
type Finding struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
	Key    string `json:"key,omitempty"`
	Port   string `json:"port,omitempty"`
	// Protocol is set when what is missing is Port under this protocol only.
	Protocol string `json:"protocol,omitempty"`
	Section  string `json:"section,omitempty"`
}

// Skip is a reference to something not in the input that is not reported as a
// finding. Why names the escape that took it.
type Skip struct {
	Finding
	Why string `json:"why"`
}

// Report is the result of Run. Findings and Skipped have the order of the
// graph's edges, which Build sorts by From, To and Reason. Those about keys
// follow, by From, To, Reason and Key, then those about ports, by From, To,
// Reason, Port and Protocol, then those about listeners, by From, To, Reason and
// Section, then those about images, by From and To, and then those about
// selectors, by From and To.
type Report struct {
	Findings []Finding
	Skipped  []Skip
	// Warnings holds one line for each ignore entry that could not be read.
	Warnings []string
	// Stale counts the baseline entries that no broken reference matches.
	Stale int
	// Sources says, by ID, where objects are first declared. The outputs give a
	// finding and a skip the location of its From.
	Sources map[string]parser.Source
	// asked holds the protocols that each Service asks for a targetPort name
	// under, which Changes needs for a finding that names none.
	asked map[targetPortName][]string
	// copies holds the findings left out because they repeat one about a
	// controller. Their objects have the reference all the same, which Changes
	// needs.
	copies []Finding
	// laterAsked holds, for each candidate that asks for a name that is filled in
	// later, that name, and laterWritten every such name that the input writes
	// anywhere or that a candidate asks for. claimStems holds what each
	// StatefulSet names its claims by, which it makes without writing their
	// names. Changes needs all three.
	laterAsked   map[Finding]string
	laterWritten map[string]bool
	claimStems   map[string]bool
	// numbers holds every "${...}" that is written where only a number fits,
	// orNumber the candidates whose name may be a port number as well, and unsure
	// those whose object may not be at fault once a "${...}" is filled in. Changes
	// needs these three too.
	numbers          map[string]bool
	orNumber, unsure map[Finding]bool
	// made holds the IDs of what something in the input makes, declared or not.
	// Changes needs it to see a maker go.
	made map[string]bool
}

// targetPortName is a targetPort name of the Service with an ID.
type targetPortName struct{ service, name string }

// Options adjusts Run.
type Options struct {
	// Excluded reports whether the run leaves r out. Nil means nothing is.
	Excluded func(dependency.Ref) bool
	// Read reports whether the run read the objects of a kind. Nil means every
	// kind was read.
	Read func(schema.GroupKind) bool
	// ScopeFrom holds further objects whose CustomResourceDefinitions count as
	// those of the graph do, as dependency.Options.ScopeFrom does.
	ScopeFrom []*unstructured.Unstructured
	// Complete says that the input holds every object of the kinds that were
	// read, as the lists of a whole cluster do. A target that is missing from
	// them does not exist, so none is external, and every name is read as it is
	// written, with any "${...}" in it.
	Complete bool
	// AsWritten reads a name that is asked for as it is written, with any
	// "${...}" in it, as Changes needs. One that is declared may still be what a
	// plain name asks for.
	AsWritten bool
	// AssumeExists matches targets that exist although the input lacks them.
	AssumeExists []dependency.Pattern
	// Baseline lists findings that are already known.
	Baseline []Finding
	// Images also reports container images that have no digest and either no
	// tag or the tag "latest". Without it, Baseline entries about images are
	// neither used nor counted as stale.
	Images bool
	// Selectors also reports a Service, PodDisruptionBudget or NetworkPolicy
	// whose selector matches no pods in the input. Without it, Baseline entries
	// about selectors are neither used nor counted as stale.
	Selectors bool
	// NamespaceGiven is that of the graph's dependency.Options: an object that
	// wrote no namespace is in the one it has.
	NamespaceGiven bool
	// Sources says where the objects of the graph are declared. It only adds to
	// the outputs, and no escape or baseline depends on it.
	Sources parser.Sources
}

// candidate is one reason of an edge whose To is not declared.
type candidate struct {
	from, to dependency.Ref
	reason   dependency.Reason
}

func (c candidate) finding() Finding {
	reason := c.reason.Name
	// A refs file names a reason after its field. The reference must not be taken
	// for the warning of an opt-in rule that has that name.
	if _, taken := optInRuleOf(reason); taken {
		reason = "refs:" + reason
	}
	return Finding{From: c.from.ID(), To: c.to.ID(), Reason: reason}
}

// partCandidate is something that from reads of to, which is declared without
// it. assumed says that something else fills it in, unread that it may be in
// what the run did not read, unsure that to may not be at fault once a "${...}"
// is filled in, untold that not even the input as written says whether it is,
// and orNumber that a port number may be written for the name.
type partCandidate struct {
	from, to dependency.Ref
	finding  Finding
	assumed  bool
	unread   bool
	unsure   bool
	untold   bool
	orNumber bool
}

// targetLink is a namedLink to objects of one kind.
type targetLink struct {
	kind schema.GroupKind
	namedLink
}

type checker struct {
	opts     Options
	declared map[dependency.Ref]bool
	// namespaces and clusterKinds say what the input has any of. An object that
	// may be cluster-scoped says nothing of a namespace, unless NamespaceGiven
	// makes it count as namespaced.
	namespaces   map[string]bool
	clusterKinds map[schema.GroupKind]bool
	ignores      map[dependency.Ref][]dependency.Pattern
	baseline     map[Finding]bool
	// asked becomes Report.asked.
	asked map[targetPortName][]string
	// made holds the objects that something in the input makes, declared or not.
	made map[dependency.Ref]bool
	// The links of the graph, as the rules about parts of objects look them up:
	// by name, what each object selects, and what owns each object.
	targets          map[targetLink][]dependency.Ref
	selected, owners map[dependency.Ref][]dependency.Ref
}

// Run reports the references of g to objects that g does not declare. It does
// not modify g.
func Run(g *dependency.Graph, opts Options) Report {
	c := newChecker(g, opts)
	report := Report{Findings: []Finding{}, Skipped: []Skip{}, Warnings: c.readIgnores(g),
		Sources: sourcesByID(g, opts.Sources), asked: c.asked, made: idsOf(c.made),
		laterAsked: make(map[Finding]string), laterWritten: c.writtenLater(g),
		claimStems: claimStems(g), numbers: c.writtenNumbers(g),
		orNumber: make(map[Finding]bool), unsure: make(map[Finding]bool)}

	matched := make(map[Finding]bool)
	c.addCandidates(&report, matched, c.candidates(g))
	c.addParts(&report, matched, c.missingKeys(g))
	c.addParts(&report, matched, slices.Concat(c.missingPorts(g), c.missingProbePorts(g), c.missingMonitorPorts(g)))
	c.addParts(&report, matched, c.missingSections(g))
	if opts.Images {
		c.checkImages(g, &report, matched)
	}
	if opts.Selectors {
		c.checkSelectors(g, &report, matched)
	}
	// Against every candidate, so that an entry which an earlier escape took
	// over is not reported as out of date.
	for _, f := range opts.Baseline {
		// An entry of an opt-in rule can only be judged when the rule ran.
		rule, optIn := optInRuleOf(f.Reason)
		if !matched[f] && (!optIn || rule.enabled(opts)) {
			report.Stale++
		}
	}

	return report
}

// optInRuleOf returns the opt-in rule that reports reason.
func optInRuleOf(reason string) (optInRule, bool) {
	i := slices.IndexFunc(optInRules, func(r optInRule) bool { return r.reason == reason })
	if i < 0 {
		return optInRule{}, false
	}
	return optInRules[i], true
}

// idsOf returns the IDs of the objects that set holds.
func idsOf(set map[dependency.Ref]bool) map[string]bool {
	ids := make(map[string]bool, len(set))
	for r := range set {
		ids[r.ID()] = true
	}
	return ids
}

// sourcesByID takes the source of the first declaration of each object of g.
func sourcesByID(g *dependency.Graph, sources parser.Sources) map[string]parser.Source {
	byID := make(map[string]parser.Source, len(sources))
	for _, n := range g.Nodes {
		if source, ok := sources[g.Object(n.Ref)]; ok {
			byID[n.ID()] = source
		}
	}
	return byID
}

// add files f under the findings, or under the skips when why names an escape.
func (r *Report) add(f Finding, why string) {
	if why != "" {
		r.Skipped = append(r.Skipped, Skip{Finding: f, Why: why})
		return
	}
	r.Findings = append(r.Findings, f)
}

// addCandidates files the references to objects that the input lacks, and marks
// each in matched.
func (c *checker) addCandidates(report *Report, matched map[Finding]bool, found []candidate) {
	needed := make(map[Finding]bool, len(found))
	for _, x := range found {
		if !x.reason.Optional {
			needed[x.finding()] = true
		}
	}
	for _, x := range found {
		f := x.finding()
		matched[f] = true
		c.noteLater(report, f, x.to.Name)
		c.file(report, needed, x.from, f, c.escape(x))
	}
}

// addParts files the candidates of one rule, sorted and each finding once, and
// marks each in matched.
func (c *checker) addParts(report *Report, matched map[Finding]bool, found []partCandidate) {
	slices.SortFunc(found, func(a, b partCandidate) int {
		x, y := a.finding, b.finding
		return cmp.Or(cmp.Compare(x.From, y.From), cmp.Compare(x.To, y.To),
			cmp.Compare(x.Reason, y.Reason), cmp.Compare(x.Key, y.Key), cmp.Compare(x.Port, y.Port),
			cmp.Compare(x.Protocol, y.Protocol), cmp.Compare(x.Section, y.Section))
	})
	found = slices.CompactFunc(found, func(a, b partCandidate) bool { return a.finding == b.finding })
	needed := make(map[Finding]bool, len(found))
	for _, x := range found {
		needed[x.finding] = true
	}
	for _, x := range found {
		matched[x.finding] = true
		c.noteLater(report, x.finding, x.finding.partValue())
		report.orNumber[x.finding] = x.orNumber
		report.unsure[x.finding] = x.unsure
		c.file(report, needed, x.from, x.finding, c.partEscape(x))
	}
}

// file adds f, which is about from, to report. A finding that only repeats one
// about a controller of from is kept aside. A skip stays listed.
func (c *checker) file(report *Report, needed map[Finding]bool, from dependency.Ref, f Finding, why string) {
	if why == "" && c.repeats(needed, from, f) {
		report.copies = append(report.copies, f)
		return
	}
	report.add(f, why)
}

// repeats reports whether a controller of from needs what f says that from
// needs, as a DeploymentConfig does for its ReplicationControllers.
func (c *checker) repeats(needed map[Finding]bool, from dependency.Ref, f Finding) bool {
	return c.givenByController(from, func(owner dependency.Ref) bool {
		same := f
		same.From = owner.ID()
		// A probe names a port of the object that has it.
		if f.To == f.From {
			same.To = same.From
		}
		return needed[same]
	})
}

func newChecker(g *dependency.Graph, opts Options) *checker {
	c := &checker{
		opts:         opts,
		declared:     make(map[dependency.Ref]bool, len(g.Nodes)),
		namespaces:   make(map[string]bool),
		clusterKinds: make(map[schema.GroupKind]bool),
		ignores:      make(map[dependency.Ref][]dependency.Pattern),
		baseline:     make(map[Finding]bool, len(opts.Baseline)),
		asked:        make(map[targetPortName][]string),
		made:         make(map[dependency.Ref]bool),
		targets:      make(map[targetLink][]dependency.Ref),
		selected:     make(map[dependency.Ref][]dependency.Ref),
		owners:       make(map[dependency.Ref][]dependency.Ref),
	}
	for _, e := range g.Edges {
		c.index(e)
	}
	withCRD := kindsWithCRD(g, opts.ScopeFrom)
	for _, n := range g.Nodes {
		// A derived graph may have left out the maker and its link.
		if n.Created {
			c.made[n.Ref] = true
		}
		if !n.Declared {
			continue
		}
		c.declared[n.Ref] = true
		if n.Namespace == "" {
			c.clusterKinds[n.GroupKind] = true
			continue
		}
		if opts.NamespaceGiven || !mayBeClusterScoped(g, n.Ref, withCRD) {
			c.namespaces[n.Namespace] = true
		}
	}
	for _, f := range opts.Baseline {
		c.baseline[f] = true
	}
	return c
}

// kindsWithCRD returns the kinds that a CustomResourceDefinition of g or of
// more defines.
func kindsWithCRD(g *dependency.Graph, more []*unstructured.Unstructured) map[schema.GroupKind]bool {
	objs := slices.Clone(more)
	for _, n := range g.Nodes {
		if n.GroupKind == crdKind {
			objs = append(objs, g.Objects(n.Ref)...)
		}
	}
	kinds := make(map[schema.GroupKind]bool)
	for _, obj := range objs {
		if obj.GroupVersionKind().GroupKind() != crdKind {
			continue
		}
		group, _, _ := unstructured.NestedString(obj.Object, "spec", "group")
		kind, _, _ := unstructured.NestedString(obj.Object, "spec", "names", "kind")
		kinds[schema.GroupKind{Group: group, Kind: kind}] = true
	}
	return kinds
}

// mayBeClusterScoped reports whether r, which the graph puts in a namespace, is
// of a custom kind that may have none: neither its CRD nor a written namespace
// says that it has one.
func mayBeClusterScoped(g *dependency.Graph, r dependency.Ref, withCRD map[schema.GroupKind]bool) bool {
	if withCRD[r.GroupKind] || dependency.BuiltInGroup(r.Group) && !clusterScopedCustom[r.GroupKind] {
		return false
	}
	objs := g.Objects(r)
	return len(objs) > 0 && !slices.ContainsFunc(objs, func(obj *unstructured.Unstructured) bool {
		return obj.GetNamespace() != ""
	})
}

// index records what e links.
func (c *checker) index(e dependency.Edge) {
	for _, r := range e.Reasons {
		if creates(r) {
			c.made[e.To] = true
		}
		link := targetLink{e.To.GroupKind, namedLink{e.From, r.Name, e.To.Name}}
		c.targets[link] = append(c.targets[link], e.To)
	}
	if slices.ContainsFunc(e.Reasons, isSelector) {
		c.selected[e.From] = append(c.selected[e.From], e.To)
	}
	if slices.ContainsFunc(e.Reasons, isOwner) {
		c.owners[e.To] = append(c.owners[e.To], e.From)
	}
}

func (c *checker) candidates(g *dependency.Graph) []candidate {
	var found []candidate
	for _, e := range g.Edges {
		if c.declared[e.To] {
			continue
		}
		for _, r := range e.Reasons {
			if !creates(r) {
				found = append(found, candidate{from: e.From, to: e.To, reason: r})
			}
		}
	}
	return found
}

// escape returns the name of the first escape that takes x, or "" if none does.
func (c *checker) escape(x candidate) string {
	switch {
	case c.excluded(x.from) || c.excluded(x.to):
		return whyExcluded
	// A PersistentVolume works without its claim, and may be reserved for a claim
	// that a StatefulSet creates later.
	case x.reason.Optional || x.reason.Name == "claimRef" && x.from.GroupKind == persistentVolumeKind:
		return whyOptional
	case !c.opts.AsWritten && c.filledLater(x.to.Name):
		return whyPlaceholder
	case c.opts.Read != nil && !c.opts.Read(x.to.GroupKind):
		return whyUnread
	case c.external(x.from, x.to):
		return whyExternal
	case c.created(x.to):
		return whyCreated
	case matchesAny(builtIn, x.to) || matchesAny(c.opts.AssumeExists, x.to):
		return whyAssumed
	case matchesAny(c.ignores[x.from], x.to):
		return whyAnnotated
	case c.baseline[x.finding()]:
		return whyBaselined
	}
	return ""
}

// partEscape is escape for a part of an object. The other escapes are about an
// object that the input lacks.
func (c *checker) partEscape(x partCandidate) string {
	switch {
	case c.excluded(x.from) || c.excluded(x.to):
		return whyExcluded
	case x.untold || !c.opts.AsWritten && (x.unsure || c.partFilledLater(x.finding)):
		return whyPlaceholder
	case x.unread:
		return whyUnread
	case c.created(x.to):
		return whyCreated
	case x.assumed:
		return whyAssumed
	case matchesAny(c.ignores[x.from], x.to):
		return whyAnnotated
	case c.baseline[x.finding]:
		return whyBaselined
	}
	return ""
}

func creates(r dependency.Reason) bool { return r.Creates }

func isOwner(r dependency.Reason) bool { return r.Class == dependency.OwnerLink }

func isSelector(r dependency.Reason) bool { return r.Class == dependency.SelectorLink }

// namesFilledLater reports whether a "${...}" is still to be filled in. A
// cluster, or another complete input, holds every name as it is.
func (c *checker) namesFilledLater() bool { return c.opts.Read == nil && !c.opts.Complete }

// filledLater reports whether name is filled in before a cluster sees it, so
// that it cannot be judged.
func (c *checker) filledLater(name string) bool {
	return c.namesFilledLater() && isPlaceholder(name)
}

// partFilledLater reports whether f is about a key, port or listener whose name
// is filled in later.
func (c *checker) partFilledLater(f Finding) bool {
	return slices.ContainsFunc([]string{f.Key, f.Port, f.Section}, c.filledLater)
}

// matches reports whether what is declared under the name declared may be what
// asked names. A name that is asked for with a "${...}" is matched as it is
// written.
func (c *checker) matches(declared, asked string) bool {
	return declared == asked || c.filledLater(declared) && !isPlaceholder(asked) && dependency.CouldBecome(declared, asked)
}

// created reports whether something in the input makes r. That says nothing of a
// cluster: what it lacks is missing, whatever was meant to make it.
func (c *checker) created(r dependency.Ref) bool {
	return c.opts.Read == nil && c.made[r]
}

func (c *checker) excluded(r dependency.Ref) bool {
	return c.opts.Excluded != nil && c.opts.Excluded(r)
}

// readsPodSources reports whether the run read every kind of podKinds. One that
// was not read may hold what no object that was read has.
func (c *checker) readsPodSources() bool {
	unread := func(gk schema.GroupKind) bool { return !c.opts.Read(gk) }
	return c.opts.Read == nil || !slices.ContainsFunc(podKinds, unread)
}

// external reports whether the input has nothing that would suggest it is meant
// to hold r, which from refers to. It is always meant to hold the namespace of
// from.
func (c *checker) external(from, r dependency.Ref) bool {
	if c.opts.Complete {
		return false
	}
	if r.Namespace == "" {
		return !c.clusterKinds[r.GroupKind]
	}
	return r.Namespace != from.Namespace && !c.namespaces[r.Namespace]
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
