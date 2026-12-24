package check

import (
	"math"
	"slices"
	"strconv"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	reasonSelector = "selector"
	gatewayGroup   = "gateway.networking.k8s.io"
	admissionGroup = "admissionregistration.k8s.io"
	// useAnnotation is the port name by which the AWS load balancer controller
	// takes the port from an annotation.
	useAnnotation = "use-annotation"
	webhookPort   = "443"
)

var (
	serviceKind = schema.GroupKind{Kind: "Service"}

	// workloadGroups are the groups of the built-in kinds that have pods.
	workloadGroups = []string{"", "apps", "batch"}
	// runOnce holds the kinds whose pods are not kept running.
	runOnce = map[schema.GroupKind]bool{
		{Kind: "Pod"}:                     true,
		{Group: "batch", Kind: "Job"}:     true,
		{Group: "batch", Kind: "CronJob"}: true,
	}

	routeBackends = backendRule{
		reason:     "backendRef",
		paths:      [][]string{{"spec", "rules", "backendRefs"}},
		namespaced: true,
		port:       routePort,
	}
	webhookBackends = backendRule{
		reason:     "webhookService",
		paths:      [][]string{{"webhooks", "clientConfig", "service"}},
		namespaced: true,
		port:       defaultedPort,
	}

	// backendRules holds the kinds that name a port of a Service, and where.
	backendRules = map[schema.GroupKind]backendRule{
		{Group: "networking.k8s.io", Kind: "Ingress"}: {
			reason: "ingressBackend",
			paths: [][]string{
				{"spec", "defaultBackend", "service"},
				{"spec", "rules", "http", "paths", "backend", "service"},
			},
			port: ingressPort,
		},
		{Group: gatewayGroup, Kind: "HTTPRoute"}:                        routeBackends,
		{Group: gatewayGroup, Kind: "GRPCRoute"}:                        routeBackends,
		{Group: gatewayGroup, Kind: "TLSRoute"}:                         routeBackends,
		{Group: gatewayGroup, Kind: "TCPRoute"}:                         routeBackends,
		{Group: gatewayGroup, Kind: "UDPRoute"}:                         routeBackends,
		{Group: admissionGroup, Kind: "ValidatingWebhookConfiguration"}: webhookBackends,
		{Group: admissionGroup, Kind: "MutatingWebhookConfiguration"}:   webhookBackends,
		{Group: "apiregistration.k8s.io", Kind: "APIService"}: {
			reason:     "apiService",
			paths:      [][]string{{"spec", "service"}},
			namespaced: true,
			port:       defaultedPort,
		},
		{Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition"}: {
			reason:     "conversionWebhook",
			paths:      [][]string{{"spec", "conversion", "webhook", "clientConfig", "service"}},
			namespaced: true,
			port:       defaultedPort,
		},
	}
)

// port is a port as something names it: by its number or by its name.
type port struct {
	value string
	named bool
}

// backendRule says where a kind names Services and their ports. port reads the
// one of a mapping at paths, and is false when there is none to check.
type backendRule struct {
	reason string
	paths  [][]string
	// namespaced is set where the mapping may write the namespace of the Service.
	namespaced bool
	port       func(map[string]any) (port, bool)
}

// namedLink finds the targets of one name among the links of the graph.
type namedLink struct {
	from         dependency.Ref
	reason, name string
}

// servicePorts is what the declarations of a Service say about its ports.
type servicePorts struct {
	listens []port
	// targets holds the targetPorts that are names.
	targets            []string
	external, headless bool
}

// podPorts is what the declarations of a pod source say about its ports.
type podPorts struct {
	names    []string
	declares bool
	// owned is set when another source of the same Service that can be blamed is
	// its owner.
	owned bool
}

// missingPorts returns the ports that are named and not there.
func (c *checker) missingPorts(g *dependency.Graph) []partCandidate {
	found := missingBackendPorts(g)
	unread := !c.readsPodSources()
	for _, x := range missingTargetPorts(g) {
		x.unread = unread
		found = append(found, x)
	}
	return found
}

// missingBackendPorts returns the ports that an object names and the Service it
// names does not have.
func missingBackendPorts(g *dependency.Graph) []partCandidate {
	services := linkedTargets(g, serviceKind)
	var found []partCandidate
	for _, n := range g.Nodes {
		rule, ok := backendRules[n.GroupKind]
		if !ok {
			continue
		}
		for _, obj := range g.Objects(n.Ref) {
			for _, backend := range rule.backends(obj) {
				name, _ := backend["name"].(string)
				namespace, known := rule.namespaceOf(n.Ref, backend)
				want, ok := rule.port(backend)
				if !known || !ok {
					continue
				}
				to, lacks := lackingService(g, services[namedLink{n.Ref, rule.reason, name}], namespace, want)
				if !lacks {
					continue
				}
				f := Finding{From: n.ID(), To: to.ID(), Reason: rule.reason, Port: want.value}
				found = append(found, partCandidate{from: n.Ref, to: to, finding: f})
			}
		}
	}
	return found
}

// backends returns the mappings of obj that name a Service.
func (r backendRule) backends(obj *unstructured.Unstructured) []map[string]any {
	var found []map[string]any
	for _, p := range r.paths {
		found = append(found, mappingsAt(obj.Object, p)...)
	}
	return found
}

// namespaceOf returns where the Service of backend must be: the namespace that
// it writes, else that of from. known is false when what is written cannot be
// read.
func (r backendRule) namespaceOf(from dependency.Ref, backend map[string]any) (namespace string, known bool) {
	written := backend["namespace"]
	if !r.namespaced || written == nil || written == "" {
		return from.Namespace, true
	}
	namespace, known = written.(string)
	return namespace, known
}

// mappingsAt returns the mappings at path, walking the lists on the way.
func mappingsAt(v any, path []string) []map[string]any {
	if list, ok := v.([]any); ok {
		var found []map[string]any
		for _, item := range list {
			found = append(found, mappingsAt(item, path)...)
		}
		return found
	}
	m, ok := v.(map[string]any)
	switch {
	case !ok:
		return nil
	case len(path) == 0:
		return []map[string]any{m}
	}
	return mappingsAt(m[path[0]], path[1:])
}

// linkedTargets returns the links of the graph to objects of kind.
func linkedTargets(g *dependency.Graph, kind schema.GroupKind) map[namedLink][]dependency.Ref {
	targets := make(map[namedLink][]dependency.Ref)
	for _, e := range g.Edges {
		if e.To.GroupKind != kind {
			continue
		}
		for _, r := range e.Reasons {
			link := namedLink{e.From, r.Name, e.To.Name}
			targets[link] = append(targets[link], e.To)
		}
	}
	return targets
}

// lackingService returns the Service of targets in namespace, and whether it
// surely lacks the port. The graph also guesses a Service in another namespace,
// which the object could not use.
func lackingService(g *dependency.Graph, targets []dependency.Ref, namespace string, want port) (dependency.Ref, bool) {
	i := slices.IndexFunc(targets, func(r dependency.Ref) bool { return r.Namespace == namespace })
	if i < 0 {
		return dependency.Ref{}, false
	}
	s, ok := readService(g.Objects(targets[i]))
	return targets[i], ok && !s.external && !slices.Contains(s.listens, want)
}

// ingressPort reads the "port" of an Ingress backend, which has a name or a
// number.
func ingressPort(backend map[string]any) (port, bool) {
	fields, _ := backend["port"].(map[string]any)
	name, number := fields["name"], fields["number"]
	if name == nil || name == "" {
		value, ok := portNumber(number)
		return port{value: value}, ok
	}
	s, ok := name.(string)
	// A number is an int64 from a cluster and a float64 from a file.
	unset := number == nil || number == int64(0) || number == float64(0)
	if !ok || !unset || !isPortName(s) || s == useAnnotation {
		return port{}, false
	}
	return port{value: s, named: true}, true
}

func routePort(ref map[string]any) (port, bool) {
	// A custom kind may be called Service too.
	for field, core := range map[string]string{"kind": "Service", "group": "", "apiGroup": "", "apiVersion": "v1"} {
		if v := ref[field]; v != nil && v != "" && v != core {
			return port{}, false
		}
	}
	value, ok := portNumber(ref["port"])
	return port{value: value}, ok
}

// defaultedPort reads the port of a webhook or API service, which is 443 where
// none is written.
func defaultedPort(service map[string]any) (port, bool) {
	if service["port"] == nil {
		return port{value: webhookPort}, true
	}
	value, ok := portNumber(service["port"])
	return port{value: value}, ok
}

// portNumber returns v as a port number is written.
func portNumber(v any) (string, bool) {
	switch n := v.(type) {
	case int64:
		return strconv.FormatInt(n, 10), n > 0
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64), n > 0 && n == math.Trunc(n)
	}
	return "", false
}

// isPortName tells a name from a number in quotes, and from nothing.
func isPortName(s string) bool {
	_, err := strconv.Atoi(s)
	return s != "" && err != nil
}

// readService reads every declaration of a Service. ok is false when there is
// none, or when one cannot be read and so its ports cannot be told.
func readService(objs []*unstructured.Unstructured) (s servicePorts, ok bool) {
	for _, obj := range objs {
		spec, isMap := obj.Object["spec"].(map[string]any)
		if !isMap && obj.Object["spec"] != nil {
			return s, false
		}
		kind, isString := spec["type"].(string)
		if !isString && spec["type"] != nil {
			return s, false
		}
		s.external = s.external || kind == "ExternalName"
		s.headless = s.headless || spec["clusterIP"] == "None"
		if !s.addPorts(spec["ports"]) {
			return s, false
		}
	}
	return s, len(objs) > 0
}

// addPorts adds the "ports" of a Service, and is false if they cannot be read.
func (s *servicePorts) addPorts(v any) bool {
	ports, ok := entries(v)
	for _, p := range ports {
		if p["port"] != nil {
			number, isNumber := portNumber(p["port"])
			ok = ok && isNumber
			s.listens = append(s.listens, port{value: number})
		}
		if p["name"] != nil {
			name, isString := p["name"].(string)
			ok = ok && isString
			s.listens = append(s.listens, port{value: name, named: true})
		}
		if target, _ := p["targetPort"].(string); isPortName(target) {
			s.targets = append(s.targets, target)
		}
	}
	return ok
}

// entries returns the mappings of an optional list. ok is false when v is
// something else, or holds something else.
func entries(v any) (found []map[string]any, ok bool) {
	list, isList := v.([]any)
	found = mappings(v)
	return found, v == nil || isList && len(found) == len(list)
}

// missingTargetPorts returns the named targetPorts of a Service that no pod it
// selects has.
func missingTargetPorts(g *dependency.Graph) []partCandidate {
	selected, owners := selectedSources(g), ownersOf(g)
	var found []partCandidate
	for _, n := range g.Nodes {
		if n.GroupKind != serviceKind {
			continue
		}
		s, ok := readService(g.Objects(n.Ref))
		// Kubernetes ignores the targetPort of a headless Service.
		if !ok || s.external || s.headless || len(s.targets) == 0 {
			continue
		}
		sources := selected[n.Ref]
		// A Service selects pods of its own namespace only. The graph also guesses
		// sources elsewhere, and one of those may be the one that has the name.
		if slices.ContainsFunc(sources, func(r dependency.Ref) bool { return r.Namespace != n.Namespace }) {
			continue
		}
		pods, ok := readSources(g, sources, owners)
		if !ok {
			continue
		}
		for _, name := range s.targets {
			for _, to := range sourcesWithout(sources, pods, name) {
				f := Finding{From: n.ID(), To: to.ID(), Reason: reasonSelector, Port: name}
				found = append(found, partCandidate{from: n.Ref, to: to, finding: f})
			}
		}
	}
	return found
}

// selectedSources returns the pod sources that the graph links to each object
// by its selector.
func selectedSources(g *dependency.Graph) map[dependency.Ref][]dependency.Ref {
	selected := make(map[dependency.Ref][]dependency.Ref)
	for _, e := range g.Edges {
		if slices.ContainsFunc(e.Reasons, func(r dependency.Reason) bool { return r.Name == reasonSelector }) {
			selected[e.From] = append(selected[e.From], e.To)
		}
	}
	return selected
}

// ownersOf returns the owners that the graph links to each object.
func ownersOf(g *dependency.Graph) map[dependency.Ref][]dependency.Ref {
	owners := make(map[dependency.Ref][]dependency.Ref)
	for _, e := range g.Edges {
		if slices.ContainsFunc(e.Reasons, func(r dependency.Reason) bool { return r.Name == reasonOwner }) {
			owners[e.To] = append(owners[e.To], e.From)
		}
	}
	return owners
}

// readSources reads the ports of each source. ok is false when one cannot be
// read, because it may be the one that has the name.
func readSources(
	g *dependency.Graph, sources []dependency.Ref, owners map[dependency.Ref][]dependency.Ref,
) ([]podPorts, bool) {
	pods := make([]podPorts, len(sources))
	for i, ref := range sources {
		for _, obj := range g.Objects(ref) {
			if !pods[i].add(obj) {
				return nil, false
			}
		}
	}
	// Only after every source is read, because that tells which can be blamed.
	for i, ref := range sources {
		pods[i].owned = slices.ContainsFunc(owners[ref], func(o dependency.Ref) bool {
			j := slices.Index(sources, o)
			return j >= 0 && blameRank(o.GroupKind, pods[j].declares) > 0
		})
	}
	return pods, true
}

// add adds the ports of the containers of obj, and is false if they cannot be
// read.
func (p *podPorts) add(obj *unstructured.Unstructured) bool {
	spec, err := dependency.PodSpec(obj)
	fields, _ := spec.(map[string]any)
	containers, ok := entries(fields["containers"])
	inits, initsOK := entries(fields["initContainers"])
	// A pod without containers is not one that was read whole.
	if err != nil || !ok || !initsOK || len(containers) == 0 {
		return false
	}
	for _, container := range slices.Concat(containers, inits) {
		ports, ok := entries(container["ports"])
		if !ok {
			return false
		}
		for _, entry := range ports {
			name, isString := entry["name"].(string)
			if !isString && entry["name"] != nil {
				return false
			}
			p.declares = true
			p.names = append(p.names, name)
		}
	}
	return true
}

// sourcesWithout returns the sources to report when none of them has the port
// name: those of the highest blameRank above zero. One whose owner can be blamed
// is not among them, because its ports are changed at its owner.
func sourcesWithout(sources []dependency.Ref, pods []podPorts, name string) []dependency.Ref {
	var blamed []dependency.Ref
	highest := 1
	for i, p := range pods {
		// The operator of a custom kind may add the port.
		custom := !slices.Contains(workloadGroups, sources[i].Group)
		if slices.Contains(p.names, name) || custom && !p.declares {
			return nil
		}
		if p.owned {
			continue
		}
		rank := blameRank(sources[i].GroupKind, p.declares)
		if rank < highest {
			continue
		}
		if rank > highest {
			blamed, highest = nil, rank
		}
		blamed = append(blamed, sources[i])
	}
	return blamed
}

// blameRank says how surely a source should have had a port that it lacks. A
// workload that is kept running comes before a Pod, Job or CronJob. One of those
// without ports ranks zero and is never blamed: the test Pod of a chart has the
// labels of the app, which an operator may run.
func blameRank(gk schema.GroupKind, declares bool) int {
	switch {
	case !runOnce[gk] && declares:
		return 3
	case !runOnce[gk]:
		return 2
	case declares:
		return 1
	}
	return 0
}
