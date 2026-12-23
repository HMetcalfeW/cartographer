package check

import (
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

var (
	// probeFields are the fields of a container that name a port to reach it
	// by. The last step of each is the reason of a finding.
	probeFields = [][]string{
		{"livenessProbe"},
		{"readinessProbe"},
		{"startupProbe"},
		{"lifecycle", "postStart"},
		{"lifecycle", "preStop"},
	}
	// portHandlers are the handlers of a probe or hook that take a port by name.
	portHandlers = []string{"httpGet", "tcpSocket"}
)

// containerKey tells the containers of one pod spec apart.
type containerKey struct{ list, name string }

// namedPort is a port name that the field reason of a container asks for.
type namedPort struct {
	container    containerKey
	reason, port string
}

// declaredContainer is what the declarations of one container say.
type declaredContainer struct {
	ports []string
	// whole is set when a declaration has an image, which the API server
	// requires. A patch may leave it out, and the ports along with it.
	whole bool
	// unread is set when the ports cannot be told.
	unread bool
}

// missingProbePorts returns the port names that a probe or lifecycle hook asks
// for and its own container does not declare.
func missingProbePorts(g *dependency.Graph) []partCandidate {
	var found []partCandidate
	for _, n := range g.Nodes {
		containers, asked := readContainers(g.Objects(n.Ref))
		for _, a := range asked {
			c := containers[a.container]
			// The operator of a custom kind may add the port, as for a targetPort.
			added := len(c.ports) == 0 && !slices.Contains(workloadGroups, n.Group)
			if !c.whole || c.unread || added || slices.Contains(c.ports, a.port) {
				continue
			}
			f := Finding{From: n.ID(), To: n.ID(), Reason: a.reason, Port: a.port}
			found = append(found, partCandidate{from: n.Ref, to: n.Ref, finding: f})
		}
	}
	return found
}

// readContainers merges the containers of every declaration of an object, so
// that a patch is read with the ports of what it patches.
func readContainers(objs []*unstructured.Unstructured) (map[containerKey]declaredContainer, []namedPort) {
	containers := make(map[containerKey]declaredContainer)
	var asked []namedPort
	for _, obj := range objs {
		// Build has already warned about a pod spec that cannot be reached.
		spec, _ := dependency.PodSpec(obj)
		fields, _ := spec.(map[string]any)
		for _, list := range []string{"containers", "initContainers"} {
			for _, container := range mappings(fields[list]) {
				name, _ := container["name"].(string)
				key := containerKey{list, name}
				c := containers[key]
				c.add(container)
				containers[key] = c
				asked = append(asked, namedPorts(key, container)...)
			}
		}
	}
	return containers, asked
}

func (c *declaredContainer) add(container map[string]any) {
	image, _ := container["image"].(string)
	c.whole = c.whole || image != ""
	ports, ok := entries(container["ports"])
	c.unread = c.unread || !ok
	for _, p := range ports {
		name, isString := p["name"].(string)
		c.unread = c.unread || !isString && p["name"] != nil || isPlaceholder(name)
		c.ports = append(c.ports, name)
	}
}

// namedPorts returns the ports that container is reached by under a name. A
// number, in quotes too, needs no declaration.
func namedPorts(key containerKey, container map[string]any) []namedPort {
	var found []namedPort
	for _, field := range probeFields {
		for _, holder := range mappingsAt(container, field) {
			for _, handler := range portHandlers {
				fields, _ := holder[handler].(map[string]any)
				name, _ := fields["port"].(string)
				if isPortName(name) && !isPlaceholder(name) {
					found = append(found, namedPort{container: key, reason: field[len(field)-1], port: name})
				}
			}
		}
	}
	return found
}

// isPlaceholder reports whether s has a "${...}" that Flux or envsubst fills in
// before the cluster sees it, so that what it names cannot be told.
func isPlaceholder(s string) bool { return strings.Contains(s, "${") }
