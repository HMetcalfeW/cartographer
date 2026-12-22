package dependency_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// twoNamespacesYAML has a Deployment called "web" in each of two namespaces and
// one cluster-scoped role.
const twoNamespacesYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: one}
spec:
  template:
    spec:
      serviceAccountName: web
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: two}
spec:
  template:
    spec:
      serviceAccountName: web
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: read}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
`

func TestGenerate_TwoNamespaces_ExactOutput(t *testing.T) {
	g := buildYAML(t, twoNamespacesYAML, dependency.Options{})

	t.Run("DOT", func(t *testing.T) {
		assert.Equal(t, `digraph G {
  rankdir="LR";
  node [shape=box, style=filled];

  "ClusterRole/view" [fillcolor="#E2D9F3"];
  "ClusterRoleBinding/read" [fillcolor="#E2D9F3"];
  "one/Deployment/web" [fillcolor="#DAEEF3"];
  "one/ServiceAccount/web" [fillcolor="#E2D9F3"];
  "two/Deployment/web" [fillcolor="#DAEEF3"];
  "two/ServiceAccount/web" [fillcolor="#E2D9F3"];

  "ClusterRoleBinding/read" -> "ClusterRole/view" [label="roleRef"];
  "one/Deployment/web" -> "one/ServiceAccount/web" [label="serviceAccount"];
  "two/Deployment/web" -> "two/ServiceAccount/web" [label="serviceAccount"];

  "legend" [shape=plaintext, style="", label=<
    <TABLE BORDER="0" CELLBORDER="1" CELLSPACING="0" CELLPADDING="6">
    <TR><TD COLSPAN="2"><B>Legend</B></TD></TR>
    <TR><TD BGCOLOR="#DAEEF3">    </TD><TD>Workloads</TD></TR>
    <TR><TD BGCOLOR="#E2D9F3">    </TD><TD>RBAC</TD></TR>
    </TABLE>
  >];
  { rank=sink; "legend"; }
}
`, dependency.GenerateDOT(g))
	})

	t.Run("Mermaid", func(t *testing.T) {
		assert.Equal(t, `flowchart LR
    n1["ClusterRole/view"]
    n2["ClusterRoleBinding/read"]
    n3["one/Deployment/web"]
    n4["one/ServiceAccount/web"]
    n5["two/Deployment/web"]
    n6["two/ServiceAccount/web"]
    n2 --> |roleRef| n1
    n3 --> |serviceAccount| n4
    n5 --> |serviceAccount| n6

    classDef workloads fill:#DAEEF3,stroke:#333
    classDef rbac fill:#E2D9F3,stroke:#333
    class n3,n5 workloads
    class n1,n2,n4,n6 rbac
`, dependency.GenerateMermaid(g))
	})

	t.Run("JSON", func(t *testing.T) {
		assert.JSONEq(t, `{
  "nodes": [
    {"id": "ClusterRole/view", "group": "rbac", "apiGroup": "rbac.authorization.k8s.io", "namespace": "", "declared": false},
    {"id": "ClusterRoleBinding/read", "group": "rbac", "apiGroup": "rbac.authorization.k8s.io", "namespace": "", "declared": true},
    {"id": "one/Deployment/web", "group": "workloads", "apiGroup": "apps", "namespace": "one", "declared": true},
    {"id": "one/ServiceAccount/web", "group": "rbac", "apiGroup": "", "namespace": "one", "declared": false},
    {"id": "two/Deployment/web", "group": "workloads", "apiGroup": "apps", "namespace": "two", "declared": true},
    {"id": "two/ServiceAccount/web", "group": "rbac", "apiGroup": "", "namespace": "two", "declared": false}
  ],
  "edges": [
    {"from": "ClusterRoleBinding/read", "to": "ClusterRole/view", "reason": "roleRef"},
    {"from": "one/Deployment/web", "to": "one/ServiceAccount/web", "reason": "serviceAccount"},
    {"from": "two/Deployment/web", "to": "two/ServiceAccount/web", "reason": "serviceAccount"}
  ]
}`, dependency.GenerateJSON(g))
	})
}

// Cluster-scoped nodes have no namespace, so they do not make a graph span two.
func TestGenerate_OneNamespaceLabels(t *testing.T) {
	g := buildYAML(t, `
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: view, namespace: prod}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
`, dependency.Options{})

	assert.Contains(t, dependency.GenerateDOT(g), `"RoleBinding/view" -> "ClusterRole/view"`)
	mermaid := dependency.GenerateMermaid(g)
	assert.Contains(t, mermaid, `["RoleBinding/view"]`)
	assert.NotContains(t, mermaid, "prod/")
	assert.Contains(t, dependency.GenerateJSON(g), `"from": "prod/RoleBinding/view"`)
}

func TestAssertInEveryFormat(t *testing.T) {
	g := buildYAML(t, mounting("")+object("v1", "Secret", "tls-cert", ""), dependency.Options{})

	assertInEveryFormat(t, g, "Deployment/web", "Secret/s")
}

// A node without edges is not drawn.
func TestAssertInNoFormat(t *testing.T) {
	g := buildYAML(t, mounting("")+object("v1", "Secret", "tls-cert", ""), dependency.Options{})

	assertInNoFormat(t, g, "Secret/tls-cert", "ConfigMap/absent")
}
