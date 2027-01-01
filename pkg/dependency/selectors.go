package dependency

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
)

// selectorTarget is what a selector can choose: a pod source, which is a Pod or
// a controller's pod template, with the labels its pods will carry, or a Service
// with its own labels.
type selectorTarget struct {
	ref Ref
	// service tells the Services, which only a ServiceMonitor selects, from the
	// pod sources.
	service bool
	// unwritten is true when the input gave the object no namespace.
	unwritten bool
	labels    labels.Set
	// statefulSet is the name of a StatefulSet, after which it names its pods.
	statefulSet string
	// written and writtenName are labels and statefulSet with any "${...}" in
	// them. Those two have stand-ins, which a selector is compared with.
	written     labels.Set
	writtenName string
	// later is set when one of those two has a "${...}" to fill in.
	later bool
}

// podQuery is a selector, made ready for the StatefulSets. They label each pod
// with its name and ordinal, which no template shows.
type podQuery struct {
	selector labels.Selector
	// later is set when the selector has a "${...}" to fill in.
	later bool
	// same says whether two values may be the same, for mayMatch.
	same func(a, b string) bool
	// ordinals are those to try, and empty when selector asks about neither
	// label. Only when there are some are the other fields set.
	ordinals []string
	// template holds the requirements on the labels of the template, and numbered
	// those on the two labels, which override the template.
	template, numbered labels.Selector
	// pod holds the two labels of one pod after another.
	pod labels.Set
	// owners are the StatefulSets of the pods that selector asks for by name,
	// when it does. No other can match, so this saves trying them.
	owners []string
}

const (
	// YAML reads an unquoted number or boolean as one, and a label must be a string.
	quoteAdvice = "; quote numbers and booleans"
	// The labels that differ from one pod of a StatefulSet to the next.
	podNameLabel  = "statefulset.kubernetes.io/pod-name"
	podIndexLabel = "apps.kubernetes.io/pod-index"
)

var (
	jobKind = schema.GroupKind{Group: "batch", Kind: "Job"}
)

// isBuiltIn reports whether obj belongs to a Kubernetes API group.
func isBuiltIn(obj *unstructured.Unstructured) bool {
	return BuiltInGroup(obj.GroupVersionKind().Group)
}

// PodLabels returns the labels that the pods of obj will carry. ok is false when
// selectors cannot select obj, which then runs no pods. An error says that obj
// runs pods whose labels cannot be read, and quotes no value.
func PodLabels(obj *unstructured.Unstructured) (podLabels labels.Set, ok bool, err error) {
	if obj == nil {
		return nil, false, nil
	}
	specPath, ok := podSpecPath(obj)
	if !ok {
		return nil, false, nil
	}
	// The pod's metadata sits next to its spec.
	templatePath := specPath[:len(specPath)-1]
	// Outside the built-in groups a workload kind name alone does not mean the
	// object runs pods. A Pod is its own template, so it always has one.
	if !isBuiltIn(obj) {
		raw, _, _ := unstructured.NestedFieldNoCopy(obj.Object, templatePath...)
		if _, ok := raw.(map[string]any); !ok {
			return nil, false, nil
		}
	}

	labelPath := append(slices.Clone(templatePath), "metadata", "labels")
	// An empty "labels:" key is null, which means no labels.
	set, _, err := unstructured.NestedNullCoercingStringMap(obj.Object, labelPath...)
	if err != nil {
		return nil, true, shapeError(obj.Object, labelPath...)
	}
	return labels.Set(set), true, nil
}

// addTarget records obj if selectors can select it or its pods. Those with no
// labels are targets too, because empty selectors and DoesNotExist/NotIn
// requirements select them.
func (b *builder) addTarget(ref Ref, obj *unstructured.Unstructured) {
	if ref.GroupKind == serviceKind {
		b.addServiceTarget(ref, obj)
		return
	}
	podLabels, ok, err := PodLabels(obj)
	if err != nil {
		slog.Warn("Ignoring pod labels that are not a string map", "id", ref.ID(), "error", err)
		return
	}
	if !ok {
		return
	}
	target := selectorTarget{ref: ref, unwritten: unwritten(ref, obj), labels: podLabels}
	switch gk := obj.GroupVersionKind().GroupKind(); {
	// The parser writes a generateName as "<prefix>*": the cluster has still to
	// choose the name, so no label can be told from it.
	case strings.HasSuffix(obj.GetName(), "*"):
	case gk == statefulSetKind:
		target.statefulSet = obj.GetName()
	case gk == jobKind:
		target.labels = jobPodLabels(obj, podLabels)
	}
	b.record(target)
}

// record keeps t for selectors to choose from. A cluster holds every label and
// name as it is, so none of them is filled in later.
func (b *builder) record(t selectorTarget) {
	t.written, t.writtenName = t.labels, t.statefulSet
	if !b.fromCluster {
		t.labels = maps.Clone(t.labels)
		standInLabels(t.labels)
		t.statefulSet, _ = standIn(t.statefulSet)
		t.later = holdsPlaceholder(t.written) || len(PlaceholderSpans(t.writtenName)) > 0
	}
	b.targets = append(b.targets, t)
}

// holdsPlaceholder reports whether a value of set has a "${...}".
func holdsPlaceholder(set labels.Set) bool {
	for _, value := range set {
		if len(PlaceholderSpans(value)) > 0 {
			return true
		}
	}
	return false
}

// unwritten reports whether the input gave obj, which is ref, no namespace
// although its kind has one.
func unwritten(ref Ref, obj *unstructured.Unstructured) bool {
	return ref.Namespace != "" && obj.GetNamespace() == ""
}

// jobPodLabels adds to the labels of the template of job those that name it,
// which Kubernetes leaves out when the selector of the Job is written by hand.
func jobPodLabels(job *unstructured.Unstructured, template labels.Set) labels.Set {
	if manual, _, _ := unstructured.NestedBool(job.Object, "spec", "manualSelector"); manual {
		return template
	}
	name := job.GetName()
	return labels.Merge(template, labels.Set{"job-name": name, "batch.kubernetes.io/job-name": name})
}

// PodSelector returns the selector by which a Service, NetworkPolicy or
// PodDisruptionBudget chooses pods, and the reason of the links it makes. Both
// are empty for any other object: a custom resource of one of these kinds has
// its own selector semantics. A value with a "${...}" matches only labels that
// Build has written stand-ins into, and MatchFilled matches it with others.
func PodSelector(obj *unstructured.Unstructured) (selector labels.Selector, reason string, err error) {
	return podSelector(obj, false)
}

// PodSelector is PodSelector for an object of g, read as Build read it. What was
// read from a cluster has no "${...}" to fill in, so a value with one is as
// invalid as any other.
func (g *Graph) PodSelector(obj *unstructured.Unstructured) (selector labels.Selector, reason string, err error) {
	return podSelector(obj, g.fromCluster)
}

func podSelector(obj *unstructured.Unstructured, literal bool) (selector labels.Selector, reason string, err error) {
	if !isBuiltIn(obj) {
		return nil, "", nil
	}
	switch obj.GetKind() {
	case "Service":
		selector, err = serviceSelector(obj, literal)
		reason = "selector"
	case "NetworkPolicy":
		// networking/v1 defaults an absent podSelector to {} (all pods).
		selector, err = labelSelector(obj, literal, labels.Everything(), "spec", "podSelector")
		reason = "podSelector"
	case "PodDisruptionBudget":
		selector, err = pdbSelector(obj, literal)
		reason = "pdbSelector"
	}
	return selector, reason, err
}

// addSelectorEdges links obj to what it selects.
func (b *builder) addSelectorEdges(src source, obj *unstructured.Unstructured) {
	b.addMonitorEdges(src, obj)
	selector, reason, err := podSelector(obj, b.fromCluster)
	if err != nil {
		slog.Warn("Ignoring invalid selector", "id", src.ref.ID(), "error", err)
		return
	}
	if reason == "" {
		return
	}
	b.linkSelected(src, ownNamespace(src), nil, false, selector, reason)
}

// ownNamespace returns the namespace that src wrote as the ones to look in, and
// none, which stands for every one, when it wrote none.
func ownNamespace(src source) []string {
	if src.namespace == "" {
		return nil
	}
	return []string{src.namespace}
}

// linkSelected links src to the targets that selector matches in namespaces, or
// in any when there are none to name. named are those that src names, which may
// be filled in; where it names none it matches its own namespace as written.
// services says which targets those are: the Services, or else the pod sources.
// Unless the namespace was given, an omitted one on either side matches any:
// rendered charts often set it on only some objects, and a lost edge is worse
// than an uncertain one.
func (b *builder) linkSelected(
	src source, namespaces, named []string, services bool, selector labels.Selector, reason string,
) {
	query := newPodQuery(selector)
	query.same = b.mayBeSame
	for _, t := range b.targets {
		if t.service != services {
			continue
		}
		inReach := len(namespaces) == 0 || t.unwritten && !b.namespaceGiven ||
			slices.Contains(namespaces, t.ref.Namespace)
		if !inReach && (b.fromCluster || !mayName(named, t.ref.Namespace)) {
			continue
		}
		switch matched, surely := query.matches(t); {
		case matched && inReach:
			b.link(src.ref, t.ref, Reason{Name: reason, Class: SelectorLink})
			pair := edgeKey{src.ref, t.ref}
			b.sure[pair] = b.sure[pair] || surely || b.fromCluster
		case !b.fromCluster && (matched || query.mayMatch(t)):
			b.may[src.ref] = append(b.may[src.ref], t.ref)
		}
	}
}

// mayBeSame is MayBeSame with the pieces of each value worked out once, because
// every selector is compared with every target.
func (b *builder) mayBeSame(x, y string) bool { return mayBeSame(x, y, b.piecesOf) }

func (b *builder) piecesOf(value string) []string {
	found, ok := b.pieces[value]
	if !ok {
		if b.pieces == nil {
			b.pieces = make(map[string][]string)
		}
		found = pieces(value)
		b.pieces[value] = found
	}
	return found
}

// mayName reports whether one of named may be namespace once every "${...}" of
// the two is filled in.
func mayName(named []string, namespace string) bool {
	return slices.ContainsFunc(named, func(name string) bool { return MayBeSame(name, namespace) })
}

// newPodQuery tries each ordinal that selector names, and one that it does not,
// which stands for all others.
func newPodQuery(selector labels.Selector) podQuery {
	requirements, _ := selector.Requirements()
	// Only a selector with a "${...}" is one that was built of stand-ins.
	_, later := selector.(writtenSelector)
	written := writtenValues(selector)
	var template, numbered []labels.Requirement
	var ordinals, owners []string
	for _, r := range requirements {
		if r.Key() != podNameLabel && r.Key() != podIndexLabel {
			template = append(template, r)
			continue
		}
		numbered = append(numbered, r)
		asked := r.Operator() == selection.Equals || r.Operator() == selection.In
		for _, value := range r.ValuesUnsorted() {
			if r.Key() == podNameLabel {
				// The stand-in for a long name may be one word, so split what is written.
				owner, ordinal, found := cutPodName(written(value))
				if asked && found {
					owners = append(owners, owner)
				}
				value = ordinal
			}
			if isOrdinal(value) {
				ordinals = append(ordinals, value)
			}
		}
	}
	if len(numbered) == 0 {
		return podQuery{selector: selector, later: later, same: MayBeSame}
	}
	other := 0
	for slices.Contains(ordinals, strconv.Itoa(other)) {
		other++
	}
	return podQuery{
		selector: selector,
		later:    later,
		same:     MayBeSame,
		ordinals: append(ordinals, strconv.Itoa(other)),
		template: labels.NewSelector().Add(template...),
		numbered: labels.NewSelector().Add(numbered...),
		pod:      labels.Set{},
		owners:   owners,
	}
}

// cutPodName cuts the name of a pod of a StatefulSet at its last "-" outside a
// "${...}". Without one, found is false and ordinal is name.
func cutPodName(name string) (owner, ordinal string, found bool) {
	parts := pieces(name)
	for i, part := range slices.Backward(parts) {
		if part == "-" {
			return strings.Join(parts[:i], ""), strings.Join(parts[i+1:], ""), true
		}
	}
	return "", name, false
}

// isOrdinal reports whether s is a decimal number without leading zeros.
func isOrdinal(s string) bool {
	return s != "" && (s == "0" || s[0] != '0') && strings.Trim(s, "0123456789") == ""
}

// matches reports whether the selector matches, as written, a pod that t can
// have. surely is set when it matches one however every "${...}" is filled in.
func (q podQuery) matches(t selectorTarget) (matched, surely bool) {
	if t.statefulSet == "" || len(q.ordinals) == 0 {
		matched = q.selector.Matches(t.labels)
		return matched, matched && (!q.mayFill(t) || q.surelyMatches(t.written))
	}
	if len(q.owners) > 0 && !slices.Contains(q.owners, t.writtenName) || !q.template.Matches(t.labels) {
		return false, false
	}
	for _, ordinal := range q.ordinals {
		// Stood in as a whole, as the selector's value is.
		name, _ := standIn(t.writtenName + "-" + ordinal)
		q.pod[podNameLabel], q.pod[podIndexLabel] = name, ordinal
		if !q.numbered.Matches(q.pod) {
			continue
		}
		matched = true
		if !q.mayFill(t) || q.surelyMatches(t.writtenPod(ordinal)) {
			return true, true
		}
	}
	return matched, false
}

// mayFill reports whether filling in a "${...}", of the selector or of t, may
// change whether they match. Without one, what matches as written is all.
func (q podQuery) mayFill(t selectorTarget) bool { return q.later || t.later }

// mayMatch reports whether the selector may match a pod that t can have, once
// every "${...}" is filled in.
func (q podQuery) mayMatch(t selectorTarget) bool {
	if !q.mayFill(t) {
		return false
	}
	may := func(pod labels.Set) bool {
		may, _ := MatchFilled(q.selector, pod, q.same)
		return may
	}
	if t.statefulSet == "" || len(q.ordinals) == 0 {
		return may(t.written)
	}
	return slices.ContainsFunc(q.ordinals, func(ordinal string) bool { return may(t.writtenPod(ordinal)) })
}

// writtenPod returns the labels of the pod of a StatefulSet with the ordinal.
func (t selectorTarget) writtenPod(ordinal string) labels.Set {
	return labels.Merge(t.written, labels.Set{podNameLabel: t.writtenName + "-" + ordinal, podIndexLabel: ordinal})
}

func (q podQuery) surelyMatches(pod labels.Set) bool {
	_, surely := MatchFilled(q.selector, pod, MayBeSame)
	return surely
}

// serviceSelector selects nothing for a Service without a selector, and for an
// ExternalName Service, whose selector Kubernetes ignores.
func serviceSelector(svc *unstructured.Unstructured, literal bool) (labels.Selector, error) {
	if svcType, _, _ := unstructured.NestedString(svc.Object, "spec", "type"); svcType == "ExternalName" {
		return labels.Nothing(), nil
	}
	path := []string{"spec", "selector"}
	raw, _, err := unstructured.NestedFieldNoCopy(svc.Object, path...)
	if err != nil {
		return nil, shapeError(svc.Object, path...)
	}
	if raw == nil {
		return labels.Nothing(), nil
	}
	set, _, err := unstructured.NestedStringMap(svc.Object, path...)
	if err != nil {
		return nil, shapeError(svc.Object, path...)
	}
	if len(set) == 0 {
		return labels.Nothing(), nil
	}
	words := standIns{literal: literal}
	for key, value := range set {
		set[key] = words.of(value)
	}
	return words.selector(labels.ValidatedSelectorFromSet(set))
}

// pdbSelector follows the API versions: a nil selector matches no pods, and an
// empty one matches none in policy/v1beta1 but all in policy/v1.
func pdbSelector(pdb *unstructured.Unstructured, literal bool) (labels.Selector, error) {
	raw, _, _ := unstructured.NestedFieldNoCopy(pdb.Object, "spec", "selector")
	if m, ok := raw.(map[string]any); ok && len(m) == 0 && pdb.GetAPIVersion() == "policy/v1beta1" {
		return labels.Nothing(), nil
	}
	return labelSelector(pdb, literal, labels.Nothing(), "spec", "selector")
}

// labelSelector decodes the metav1.LabelSelector at path. absent is used when
// the field is missing or null, and literal is that of standIns.
func labelSelector(
	obj *unstructured.Unstructured, literal bool, absent labels.Selector, path ...string,
) (labels.Selector, error) {
	raw, _, err := unstructured.NestedFieldNoCopy(obj.Object, path...)
	if err != nil {
		return nil, shapeError(obj.Object, path...)
	}
	if raw == nil {
		return absent, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, shapeError(obj.Object, path...)
	}
	var ls metav1.LabelSelector
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(m, &ls); err != nil {
		return nil, fmt.Errorf(".%s has a field of the wrong type%s", strings.Join(path, "."), quoteAdvice)
	}
	words := standIns{literal: literal}
	for key, value := range ls.MatchLabels {
		ls.MatchLabels[key] = words.of(value)
	}
	for _, expression := range ls.MatchExpressions {
		for i, value := range expression.Values {
			expression.Values[i] = words.of(value)
		}
	}
	return words.selector(metav1.LabelSelectorAsSelector(&ls))
}
