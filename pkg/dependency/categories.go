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
		{"networking", "Networking", "#E2EFDA", []string{"Service", "Ingress", "NetworkPolicy"}},
		{"config", "Config & Storage", "#FFF2CC", []string{"ConfigMap", "Secret", "PersistentVolumeClaim"}},
		{"rbac", "RBAC", "#E2D9F3", []string{
			"Role", "ClusterRole", "RoleBinding", "ClusterRoleBinding", "ServiceAccount",
		}},
		{"autoscaling", "Autoscaling & Policy", "#FCE4D6", []string{
			"HorizontalPodAutoscaler", "PodDisruptionBudget",
		}},
		otherCategory,
	}

	otherCategory = category{key: "other", label: "Other", color: "#F2F2F2"}
)

func categoryOf(kind string) category {
	for _, c := range categories {
		if slices.Contains(c.kinds, kind) {
			return c
		}
	}
	return otherCategory
}
