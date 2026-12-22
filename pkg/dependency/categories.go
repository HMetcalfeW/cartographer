package dependency

import "slices"

// category is a colour group of kinds, shown in the legend.
type category struct {
	key   string
	label string
	color string // GraphViz and Mermaid fill color
	kinds []string
}

var (
	// categories are listed in display order.
	categories = []category{
		{"workloads", "Workloads", "#DAEEF3", []string{
			"Deployment", "DaemonSet", "StatefulSet", "ReplicaSet", "Job", "CronJob", "Pod",
		}},
		{"networking", "Networking", "#E2EFDA", []string{
			"Service", "Ingress", "IngressClass", "NetworkPolicy", "Gateway", "GatewayClass", "ListenerSet",
			"HTTPRoute", "GRPCRoute", "TLSRoute", "TCPRoute", "UDPRoute",
		}},
		{"config", "Config & Storage", "#FFF2CC", []string{
			"ConfigMap", "Secret", "PersistentVolumeClaim", "PersistentVolume", "StorageClass",
		}},
		{"rbac", "RBAC", "#E2D9F3", []string{
			"Role", "ClusterRole", "RoleBinding", "ClusterRoleBinding", "ServiceAccount",
		}},
		{"autoscaling", "Autoscaling & Policy", "#FCE4D6", []string{
			"HorizontalPodAutoscaler", "PodDisruptionBudget", "VerticalPodAutoscaler", "PriorityClass",
		}},
		otherCategory,
	}

	otherCategory = category{key: "other", label: "Other", color: "#F2F2F2"}

	edgeStyles = [...]edgeStyle{
		referenceEdge: {name: "reference", line: "solid", arrow: "-->"},
		selectorEdge:  {name: "selector", line: "dashed", arrow: "-.->"},
		ownerEdge:     {name: "owner", line: "dotted", arrow: "==>"},
	}
)

// edgeClass is what kind of link an edge is. When the reasons of one edge
// differ, the lowest class wins.
type edgeClass int

const (
	referenceEdge edgeClass = iota
	selectorEdge
	ownerEdge
)

// edgeStyle is how the diagrams draw one edge class.
type edgeStyle struct {
	name  string // shown in the legend
	line  string // GraphViz edge style
	arrow string // Mermaid link
}

func classOf(e Edge) edgeClass {
	class := ownerEdge
	for _, r := range e.Reasons {
		switch r.Name {
		case "ownerRef":
		case "selector", "podSelector", "pdbSelector":
			class = min(class, selectorEdge)
		default:
			return referenceEdge
		}
	}
	return class
}

func categoryOf(kind string) category {
	for _, c := range categories {
		if slices.Contains(c.kinds, kind) {
			return c
		}
	}
	return otherCategory
}
