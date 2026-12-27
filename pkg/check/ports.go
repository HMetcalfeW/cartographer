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
	reasonSelector       = "selector"
	reasonIngressBackend = "ingressBackend"
	gatewayGroup         = "gateway.networking.k8s.io"
	// useAnnotation is the port name by which the AWS load balancer controller
	// takes the port from an annotation.
	useAnnotation = "use-annotation"
	webhookPort   = "443"
)

var (
	serviceKind = schema.GroupKind{Kind: "Service"}

	// workloadGroups are the groups of the built-in kinds that have pods.
	workloadGroups = []string{"", "apps", "batch"}
	// legacyConfigKind is OpenShift's DeploymentConfig in the core group, where
	// it is served too.
	legacyConfigKind = schema.GroupKind{Kind: "DeploymentConfig"}
	// runOnce holds the kinds whose pods are not kept running.
	runOnce = map[schema.GroupKind]bool{
		{Kind: "Pod"}:                     true,
		{Group: "batch", Kind: "Job"}:     true,
		{Group: "batch", Kind: "CronJob"}: true,
	}

	// backendPorts reads the port that a reference asks a Service for, by the
	// reason of its link. It is false when there is none to check.
	backendPorts = map[string]func(map[string]any) (port, bool){
		reasonIngressBackend: ingressPort,
		"backendRef":         routePort,
		"webhookService":     defaultedPort,
		"apiService":         defaultedPort,
		"conversionWebhook":  defaultedPort,
	}
)

// port is a port as something names it: by its number or by its name.
type port struct {
	value string
	named bool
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

// isCustom reports whether gk is a kind that an operator serves, and no
// built-in controller.
func isCustom(gk schema.GroupKind) bool {
	return gk == legacyConfigKind || !slices.Contains(workloadGroups, gk.Group)
}

// missingPorts returns the ports that are named and not there.
func (c *checker) missingPorts(g *dependency.Graph) []partCandidate {
	found := missingBackendPorts(g)
	unread := !c.readsPodSources()
	for _, x := range c.missingTargetPorts(g) {
		x.unread = unread
		found = append(found, x)
	}
	return found
}

// missingBackendPorts returns the ports that an object names and the Service it
// names does not have.
func missingBackendPorts(g *dependency.Graph) []partCandidate {
	var found []partCandidate
	for _, e := range g.Edges {
		if e.To.GroupKind != serviceKind {
			continue
		}
		s, ok := readService(g.Objects(e.To))
		if !ok || s.external {
			continue
		}
		for _, r := range e.Reasons {
			for _, want := range askedPorts(g, e, r.Name) {
				if !slices.Contains(s.listens, want) {
					f := Finding{From: e.From.ID(), To: e.To.ID(), Reason: r.Name, Port: want.value}
					found = append(found, partCandidate{from: e.From, to: e.To, finding: f})
				}
			}
		}
	}
	return found
}

// askedPorts returns the ports that the references of one reason of e ask the
// Service for.
func askedPorts(g *dependency.Graph, e dependency.Edge, reason string) []port {
	read, ok := backendPorts[reason]
	ingress := reason == reasonIngressBackend
	if !ok || ingress && e.From.Group != "networking.k8s.io" {
		return nil
	}
	var asked []port
	for _, backend := range g.References(e.From, e.To, reason) {
		namespace := backend["namespace"]
		if ingress {
			// An Ingress backend cannot say where its Service is.
			namespace = nil
		}
		if !inNamespace(e, namespace) {
			continue
		}
		if want, ok := read(backend); ok {
			asked = append(asked, want)
		}
	}
	return asked
}

// inNamespace reports whether the target of e is where a reference that writes
// namespace says it is: there, or else where the referring object is. The graph
// also guesses a target in another namespace, which the object could not use.
func inNamespace(e dependency.Edge, namespace any) bool {
	if namespace == nil || namespace == "" {
		return e.To.Namespace == e.From.Namespace
	}
	return namespace == e.To.Namespace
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
func (c *checker) missingTargetPorts(g *dependency.Graph) []partCandidate {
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
		sources := c.selected[n.Ref]
		// A Service selects pods of its own namespace only. The graph also guesses
		// sources elsewhere, and one of those may be the one that has the name.
		if slices.ContainsFunc(sources, func(r dependency.Ref) bool { return r.Namespace != n.Namespace }) {
			continue
		}
		pods, ok := readSources(g, sources, c.owners)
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
		if slices.Contains(p.names, name) || isCustom(sources[i].GroupKind) && !p.declares {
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
