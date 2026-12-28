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
	// defaultProtocol is that of a port that writes none.
	defaultProtocol = "TCP"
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

// protocolPort is a port name with its protocol, which is "" where it cannot be
// told. A targetPort that is a name finds a container port by both.
type protocolPort struct{ name, protocol string }

// entryKey is what tells which declarations are of one port: for a Service its
// number, and for a container port the name of the container too. It has no
// protocol, so that one left out can be told from those written elsewhere.
type entryKey struct{ container, number string }

// writtenProtocols holds, by merge key, the declarations of an object that write
// a protocol other than TCP for a port.
type writtenProtocols map[entryKey][]int

// sourceContainer is a container as one declaration of a pod source writes it.
type sourceContainer struct {
	declaration   int
	init          bool
	name          string
	restartPolicy any
	ports         []map[string]any
}

// servicePorts is what the declarations of a Service say about its ports.
type servicePorts struct {
	listens []port
	// numberLater is set when a port number is filled in later, so that the
	// Service may have any number.
	numberLater bool
	// targets holds the targetPorts that are names.
	targets            []protocolPort
	external, headless bool
	// mayBeExternal and mayBeHeadless are set when filling in a "${...}" may
	// make it so.
	mayBeExternal, mayBeHeadless bool
}

// podPorts is what the declarations of a pod source say about its ports.
type podPorts struct {
	// names holds the port names of every container, and ports those that a
	// targetPort can find, each with its protocol.
	names    []string
	ports    []protocolPort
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
	found := c.missingBackendPorts(g)
	unread := !c.readsPodSources()
	for _, x := range c.missingTargetPorts(g) {
		x.unread = unread
		found = append(found, x)
	}
	return found
}

// missingBackendPorts returns the ports that an object names and the Service it
// names does not have.
func (c *checker) missingBackendPorts(g *dependency.Graph) []partCandidate {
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
				// A number only matches its own text: what a "${...}" of the Service
				// stands for is skipped below, not taken as listed.
				has := func(p port) bool {
					return p.named == want.named && (p.value == want.value || want.named && c.matches(p.value, want.value))
				}
				if !slices.ContainsFunc(s.listens, has) {
					f := Finding{From: e.From.ID(), To: e.To.ID(), Reason: r.Name, Port: want.value}
					untold := !want.named && (s.numberLater || c.filledLater(want.value))
					x := partCandidate{from: e.From, to: e.To, finding: f, untold: untold, unsure: s.mayBeExternal}
					found = append(found, x)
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
		value, ok := askedNumber(number)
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
	value, ok := askedNumber(ref["port"])
	return port{value: value}, ok
}

// defaultedPort reads the port of a webhook or API service, which is 443 where
// none is written.
func defaultedPort(service map[string]any) (port, bool) {
	if service["port"] == nil {
		return port{value: webhookPort}, true
	}
	value, ok := askedNumber(service["port"])
	return port{value: value}, ok
}

// askedNumber is portNumber for a port that is asked for, whose number may be
// filled in later.
func askedNumber(v any) (string, bool) {
	if text, _ := v.(string); isPlaceholder(text) {
		return text, true
	}
	return portNumber(v)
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
	declared := make([][]map[string]any, len(objs))
	for i, obj := range objs {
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
		ip, _ := spec["clusterIP"].(string)
		s.mayBeExternal = s.mayBeExternal || dependency.CouldBecome(kind, "ExternalName")
		s.mayBeHeadless = s.mayBeHeadless || dependency.CouldBecome(ip, "None")
		ports, listed := entries(spec["ports"])
		if !listed || !s.addPorts(ports) {
			return s, false
		}
		declared[i] = ports
	}
	s.targets = namedTargets(declared)
	return s, len(objs) > 0
}

// addPorts adds the numbers and names of the "ports" of a Service, and is false
// if they cannot be read.
func (s *servicePorts) addPorts(ports []map[string]any) bool {
	ok := true
	for _, p := range ports {
		if text, _ := p["port"].(string); isPlaceholder(text) {
			s.numberLater = true
			s.listens = append(s.listens, port{value: text})
		} else if p["port"] != nil {
			number, isNumber := portNumber(p["port"])
			ok = ok && isNumber
			s.listens = append(s.listens, port{value: number})
		}
		if p["name"] != nil {
			name, isString := p["name"].(string)
			ok = ok && isString
			s.listens = append(s.listens, port{value: name, named: true})
		}
	}
	return ok
}

// namedTargets returns the targetPorts that are names, given the ports of each
// declaration of a Service.
func namedTargets(declared [][]map[string]any) []protocolPort {
	key := func(p map[string]any) entryKey { return entryKey{number: mergeNumber(p["port"])} }
	written := writtenProtocols{}
	for i, ports := range declared {
		for _, p := range ports {
			written.note(key(p), i, p)
		}
	}
	var targets []protocolPort
	for i, ports := range declared {
		for _, p := range ports {
			if target, _ := p["targetPort"].(string); isPortName(target) {
				targets = append(targets, protocolPort{name: target, protocol: written.of(key(p), i, p)})
			}
		}
	}
	return targets
}

// entries returns the mappings of an optional list. ok is false when v is
// something else, or holds something else.
func entries(v any) (found []map[string]any, ok bool) {
	list, isList := v.([]any)
	found = mappings(v)
	return found, v == nil || isList && len(found) == len(list)
}

// protocolOf returns the protocol of a port of a Service or of a container, and
// "" where it cannot be told.
func protocolOf(p map[string]any) string {
	switch s := p["protocol"].(type) {
	case nil:
		return defaultProtocol
	case string:
		if s == "" {
			return defaultProtocol
		}
		if !isPlaceholder(s) {
			return s
		}
	}
	return ""
}

func (w writtenProtocols) note(key entryKey, declaration int, p map[string]any) {
	if protocolOf(p) != defaultProtocol {
		w[key] = append(w[key], declaration)
	}
}

// of is protocolOf for a port of one of the declarations. A patch leaves out
// what it does not change, so a protocol that is not written cannot be told when
// another declaration writes one other than TCP for the same port. A declaration
// that writes such a protocol for the port itself has a second port beside it, so
// there it is TCP, however often the object is declared. One that is written
// stands: TCP in one declaration and UDP in another keep both ports, as Kustomize
// merges those of a Service by port and protocol. kubectl's strategic merge goes
// by the port alone and would keep one.
func (w writtenProtocols) of(key entryKey, declaration int, p map[string]any) string {
	unwritten := p["protocol"] == nil || p["protocol"] == ""
	if unwritten && len(w[key]) > 0 && !slices.Contains(w[key], declaration) {
		return ""
	}
	return protocolOf(p)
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
		every := slices.Concat(sources, c.maybeSelected(g, n.Ref))
		others, readable := readSources(g, every, c.owners)
		for _, want := range s.targets {
			key := targetPortName{service: n.ID(), name: want.name}
			c.asked[key] = append(c.asked[key], want.protocol)
			lacks := func(p podPorts) bool { return !p.serves(want, c.matches) }
			// When a pod has the name, only the protocol can be what is missing.
			protocol := ""
			if slices.ContainsFunc(pods, func(p podPorts) bool { return p.reaches(want.name, c.matches) }) {
				protocol = want.protocol
			}
			// What may be selected as well may have the name.
			unsure := s.mayBeExternal || s.mayBeHeadless || !readable || len(sourcesLacking(every, others, lacks)) == 0
			for _, to := range sourcesLacking(sources, pods, lacks) {
				f := Finding{From: n.ID(), To: to.ID(), Reason: reasonSelector, Port: want.name, Protocol: protocol}
				x := partCandidate{from: n.Ref, to: to, finding: f, unsure: unsure, orNumber: true}
				found = append(found, x)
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
		if !pods[i].add(g.Objects(ref)) {
			return nil, false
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

// add adds the ports of the containers in the declarations of a source, and is
// false if they cannot be read.
func (p *podPorts) add(objs []*unstructured.Unstructured) bool {
	containers, ok := sourceContainers(objs)
	if !ok {
		return false
	}
	written := writtenProtocols{}
	// sidecars names the init containers that a declaration keeps running.
	sidecars := make(map[string]bool)
	for _, c := range containers {
		sidecars[c.name] = sidecars[c.name] || c.init && mayAlwaysRestart(c.restartPolicy)
		for _, entry := range c.ports {
			written.note(c.key(entry), c.declaration, entry)
		}
	}
	for _, c := range containers {
		// An init container that is not a sidecar has ended before a Service can
		// reach the pod. A patch may leave out the restartPolicy of one.
		reached := !c.init || mayAlwaysRestart(c.restartPolicy) || c.restartPolicy == nil && sidecars[c.name]
		for _, entry := range c.ports {
			name, isString := entry["name"].(string)
			if !isString && entry["name"] != nil {
				return false
			}
			p.declares = true
			p.names = append(p.names, name)
			if reached {
				protocol := written.of(c.key(entry), c.declaration, entry)
				p.ports = append(p.ports, protocolPort{name: name, protocol: protocol})
			}
		}
	}
	return true
}

// sourceContainers returns the containers of each declaration of a pod source. ok
// is false when one cannot be read.
func sourceContainers(objs []*unstructured.Unstructured) (found []sourceContainer, ok bool) {
	for i, obj := range objs {
		spec, err := dependency.PodSpec(obj)
		fields, _ := spec.(map[string]any)
		containers, ok := entries(fields["containers"])
		inits, initsOK := entries(fields["initContainers"])
		// A pod without containers is not one that was read whole.
		if err != nil || !ok || !initsOK || len(containers) == 0 {
			return nil, false
		}
		for j, container := range slices.Concat(containers, inits) {
			ports, ok := entries(container["ports"])
			if !ok {
				return nil, false
			}
			name, _ := container["name"].(string)
			found = append(found, sourceContainer{
				declaration: i, init: j >= len(containers), name: name,
				restartPolicy: container["restartPolicy"], ports: ports,
			})
		}
	}
	return found, true
}

// key is what a port of c is merged by.
func (c sourceContainer) key(entry map[string]any) entryKey {
	return entryKey{container: c.name, number: mergeNumber(entry["containerPort"])}
}

// mergeNumber returns the port number v as entries are merged by it. Numbers
// that are filled in later are told apart by their text.
func mergeNumber(v any) string {
	if text, _ := v.(string); isPlaceholder(text) {
		return text
	}
	number, _ := portNumber(v)
	return number
}

// mayAlwaysRestart reports whether a restartPolicy is that of a sidecar, or one
// that is filled in later and may be.
func mayAlwaysRestart(policy any) bool {
	s, _ := policy.(string)
	return s == "Always" || isPlaceholder(s)
}

// serves reports whether a targetPort that asks for want may find a port of the
// pod. A protocol that cannot be told may be any.
func (p podPorts) serves(want protocolPort, matches func(declared, asked string) bool) bool {
	return slices.ContainsFunc(p.ports, func(has protocolPort) bool {
		same := has.protocol == want.protocol || has.protocol == "" || want.protocol == ""
		return matches(has.name, want.name) && same
	})
}

// reaches reports whether a Service can reach a port of the pod by name, under
// some protocol.
func (p podPorts) reaches(name string, matches func(declared, asked string) bool) bool {
	return slices.ContainsFunc(p.ports, func(has protocolPort) bool { return matches(has.name, name) })
}

// sourcesWithout is sourcesLacking for a port that is asked for by its name
// alone.
func sourcesWithout(
	sources []dependency.Ref, pods []podPorts, name string, matches func(declared, asked string) bool,
) []dependency.Ref {
	has := func(declared string) bool { return matches(declared, name) }
	lacks := func(p podPorts) bool { return !slices.ContainsFunc(p.names, has) }
	return sourcesLacking(sources, pods, lacks)
}

// sourcesLacking returns the sources to report when all of them lack a port:
// those of the highest blameRank above zero. One whose owner can be blamed is
// not among them, because its ports are changed at its owner.
func sourcesLacking(sources []dependency.Ref, pods []podPorts, lacks func(podPorts) bool) []dependency.Ref {
	var blamed []dependency.Ref
	highest := 1
	for i, p := range pods {
		// The operator of a custom kind may add the port.
		if !lacks(p) || isCustom(sources[i].GroupKind) && !p.declares {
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
