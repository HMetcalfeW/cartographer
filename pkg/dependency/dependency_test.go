package dependency_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

// TestBuildDependencies_IntegrationManifest tests the full pipeline: YAML parsing → dependency analysis.
// This exercises the same code path as `cartographer analyze --input` without needing external files.
func TestBuildDependencies_IntegrationManifest(t *testing.T) {
	manifest := `
apiVersion: v1
kind: ServiceAccount
metadata:
  name: web-sa
---
apiVersion: v1
kind: Secret
metadata:
  name: db-credentials
type: Opaque
data:
  password: cGFzc3dvcmQ=
---
apiVersion: v1
kind: Secret
metadata:
  name: tls-cert
type: kubernetes.io/tls
data:
  tls.crt: ""
  tls.key: ""
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: app-config
data:
  APP_ENV: production
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  labels:
    app: web
spec:
  replicas: 3
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      serviceAccountName: web-sa
      containers:
        - name: web
          image: nginx:latest
          env:
            - name: DB_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: db-credentials
                  key: password
          envFrom:
            - configMapRef:
                name: app-config
      volumes:
        - name: tls
          secret:
            secretName: tls-cert
---
apiVersion: v1
kind: Service
metadata:
  name: web-svc
spec:
  selector:
    app: web
  ports:
    - port: 80
      targetPort: 8080
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: web-ingress
spec:
  tls:
    - secretName: tls-cert
  rules:
    - host: example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: web-svc
                port:
                  number: 80
---
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: web-hpa
spec:
  scaleTargetRef:
    apiVersion: apps/v1
    kind: Deployment
    name: web
  minReplicas: 2
  maxReplicas: 10
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: web-pdb
spec:
  minAvailable: 1
  selector:
    matchLabels:
      app: web
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: web-netpol
spec:
  podSelector:
    matchLabels:
      app: web
  ingress:
    - from:
        - podSelector:
            matchLabels:
              app: web
`

	objs, _, err := parser.ParseYAML([]byte(manifest))
	require.NoError(t, err)
	require.Len(t, objs, 10, "expected 10 resources in manifest")

	g := build(objs...)
	assert.Equal(t, []string{
		"default/Deployment/web -envFrom-> default/ConfigMap/app-config",
		"default/Deployment/web -env-> default/Secret/db-credentials",
		"default/Deployment/web -volume-> default/Secret/tls-cert",
		"default/Deployment/web -serviceAccount-> default/ServiceAccount/web-sa",
		"default/HorizontalPodAutoscaler/web-hpa -scaleTargetRef-> default/Deployment/web",
		"default/Ingress/web-ingress -tlsSecret-> default/Secret/tls-cert",
		"default/Ingress/web-ingress -ingressBackend-> default/Service/web-svc",
		"default/NetworkPolicy/web-netpol -podSelector-> default/Deployment/web",
		"default/PodDisruptionBudget/web-pdb -pdbSelector-> default/Deployment/web",
		"default/Service/web-svc -selector-> default/Deployment/web",
	}, edgeList(g))
	assertInEveryFormat(t, g, "Service/web-svc", "Deployment/web", "Ingress/web-ingress",
		"Secret/db-credentials", "ConfigMap/app-config", "ServiceAccount/web-sa",
		"HorizontalPodAutoscaler/web-hpa")
}

// TestBuildDependencies_HelmStyleMatchExpressions exercises matchExpressions
// with app.kubernetes.io/* labels typical of Bitnami/Helm charts.
func TestBuildDependencies_HelmStyleMatchExpressions(t *testing.T) {
	manifest := `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: redis-master
  labels:
    app.kubernetes.io/name: redis
    app.kubernetes.io/component: master
spec:
  template:
    metadata:
      labels:
        app.kubernetes.io/name: redis
        app.kubernetes.io/component: master
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: redis-replicas
  labels:
    app.kubernetes.io/name: redis
    app.kubernetes.io/component: replica
spec:
  template:
    metadata:
      labels:
        app.kubernetes.io/name: redis
        app.kubernetes.io/component: replica
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: postgres
  labels:
    app.kubernetes.io/name: postgres
    app.kubernetes.io/component: primary
spec:
  template:
    metadata:
      labels:
        app.kubernetes.io/name: postgres
        app.kubernetes.io/component: primary
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: redis-master-only
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/name: redis
    matchExpressions:
      - key: app.kubernetes.io/component
        operator: In
        values: [master]
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: redis-all
spec:
  minAvailable: 1
  selector:
    matchExpressions:
      - key: app.kubernetes.io/name
        operator: In
        values: [redis]
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: not-postgres
spec:
  podSelector:
    matchExpressions:
      - key: app.kubernetes.io/name
        operator: NotIn
        values: [postgres]
`

	objs, _, err := parser.ParseYAML([]byte(manifest))
	require.NoError(t, err)
	require.Len(t, objs, 6)

	deps := dependencies(objs)

	// redis-master-only → only redis-master (name=redis AND component In [master])
	npMasterEdges := deps["NetworkPolicy/redis-master-only"]
	require.Len(t, npMasterEdges, 1)
	assert.Equal(t, "Deployment/redis-master", npMasterEdges[0].ChildID)

	// redis-all PDB → both redis deployments
	pdbEdges := deps["PodDisruptionBudget/redis-all"]
	require.Len(t, pdbEdges, 2, "redis-all should match redis-master and redis-replicas")
	pdbTargets := map[string]bool{}
	for _, e := range pdbEdges {
		pdbTargets[e.ChildID] = true
	}
	assert.True(t, pdbTargets["Deployment/redis-master"])
	assert.True(t, pdbTargets["Deployment/redis-replicas"])
	assert.False(t, pdbTargets["Deployment/postgres"])

	// not-postgres → redis-master + redis-replicas (NotIn [postgres])
	npNotPgEdges := deps["NetworkPolicy/not-postgres"]
	require.Len(t, npNotPgEdges, 2)
	npNotPgTargets := map[string]bool{}
	for _, e := range npNotPgEdges {
		npNotPgTargets[e.ChildID] = true
	}
	assert.True(t, npNotPgTargets["Deployment/redis-master"])
	assert.True(t, npNotPgTargets["Deployment/redis-replicas"])
}

// TestBuildDependencies_RBAC tests the full ServiceAccount → RoleBinding → Role chain.
func TestBuildDependencies_RBAC(t *testing.T) {
	manifest := `
apiVersion: v1
kind: ServiceAccount
metadata:
  name: app-sa
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: app-role
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: app-binding
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: app-role
subjects:
  - kind: ServiceAccount
    name: app-sa
    namespace: default
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  labels:
    app: web
spec:
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      serviceAccountName: app-sa
      containers:
        - name: web
          image: nginx
`

	objs, _, err := parser.ParseYAML([]byte(manifest))
	require.NoError(t, err)
	require.Len(t, objs, 4)

	g := build(objs...)
	assert.Equal(t, []string{
		"default/Deployment/web -serviceAccount-> default/ServiceAccount/app-sa",
		"default/RoleBinding/app-binding -roleRef-> default/Role/app-role",
		"default/RoleBinding/app-binding -subject-> default/ServiceAccount/app-sa",
	}, edgeList(g))
	assertInEveryFormat(t, g, "RoleBinding/app-binding", "Role/app-role", "ServiceAccount/app-sa")
}

// TestBuildDependencies_RBAC_HelmStyle tests RBAC with Helm-style labels and
// ClusterRoleBinding with multiple subjects.
func TestBuildDependencies_RBAC_HelmStyle(t *testing.T) {
	manifest := `
apiVersion: v1
kind: ServiceAccount
metadata:
  name: prometheus
  labels:
    app.kubernetes.io/name: prometheus
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: grafana
  labels:
    app.kubernetes.io/name: grafana
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: monitoring-reader
rules:
  - apiGroups: [""]
    resources: ["pods", "nodes", "services"]
    verbs: ["get", "list", "watch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: monitoring-binding
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: monitoring-reader
subjects:
  - kind: ServiceAccount
    name: prometheus
    namespace: monitoring
  - kind: ServiceAccount
    name: grafana
    namespace: monitoring
  - kind: Group
    name: system:monitoring
`

	objs, _, err := parser.ParseYAML([]byte(manifest))
	require.NoError(t, err)
	require.Len(t, objs, 4)

	// The Group subject is skipped.
	g := build(objs...)
	assert.Equal(t, []string{
		"ClusterRoleBinding/monitoring-binding -roleRef-> ClusterRole/monitoring-reader",
		"ClusterRoleBinding/monitoring-binding -subject-> default/ServiceAccount/grafana",
		"ClusterRoleBinding/monitoring-binding -subject-> default/ServiceAccount/prometheus",
	}, edgeList(g))
	assertInEveryFormat(t, g, "ClusterRoleBinding/monitoring-binding",
		"ClusterRole/monitoring-reader", "ServiceAccount/prometheus", "ServiceAccount/grafana")
}

// selectorFormatsYAML models the canonical StatefulSet tutorial (labels only on
// the pod template), a CronJob, a bare Pod, and a Deployment whose own metadata
// labels match the selectors but whose pod template labels do not.
const selectorFormatsYAML = `
apiVersion: v1
kind: Service
metadata:
  name: nginx
spec:
  selector:
    app: nginx
---
apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: web
spec:
  serviceName: nginx
  selector:
    matchLabels:
      app: nginx
  template:
    metadata:
      labels:
        app: nginx
    spec:
      containers:
        - name: nginx
          image: nginx
---
apiVersion: v1
kind: Pod
metadata:
  name: bare
  labels:
    app: nginx
---
apiVersion: batch/v1
kind: CronJob
metadata:
  name: nightly
spec:
  schedule: "0 0 * * *"
  jobTemplate:
    spec:
      template:
        metadata:
          labels:
            app: nginx
        spec:
          restartPolicy: Never
          containers:
            - name: job
              image: busybox
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: decoy
  labels:
    app: nginx
spec:
  selector:
    matchLabels:
      app: other
  template:
    metadata:
      labels:
        app: other
    spec:
      containers:
        - name: decoy
          image: busybox
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: allow-nginx
spec:
  podSelector:
    matchExpressions:
      - key: app
        operator: In
        values: [nginx]
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: nginx-pdb
spec:
  minAvailable: 1
  selector:
    matchLabels:
      app: nginx
`

func TestBuildDependencies_PodTemplateSelectors_AllFormats(t *testing.T) {
	objs, _, err := parser.ParseYAML([]byte(selectorFormatsYAML))
	require.NoError(t, err)
	require.Len(t, objs, 7)

	deps := dependencies(objs)

	type edge struct{ from, to, reason string }
	var want []edge
	for _, p := range []struct{ from, reason string }{
		{"Service/nginx", "selector"},
		{"NetworkPolicy/allow-nginx", "podSelector"},
		{"PodDisruptionBudget/nginx-pdb", "pdbSelector"},
	} {
		for _, to := range []string{"StatefulSet/web", "Pod/bare", "CronJob/nightly"} {
			want = append(want, edge{p.from, to, p.reason})
		}
	}

	t.Run("edges", func(t *testing.T) {
		for _, e := range want {
			assert.Contains(t, deps[e.from], dep{ChildID: e.to, Reason: e.reason})
		}
		for _, parent := range []string{"Service/nginx", "NetworkPolicy/allow-nginx", "PodDisruptionBudget/nginx-pdb"} {
			assert.Len(t, deps[parent], 3, parent)
		}
	})

	t.Run("every format", func(t *testing.T) {
		g := build(objs...)
		assertInEveryFormat(t, g, "Service/nginx", "NetworkPolicy/allow-nginx", "PodDisruptionBudget/nginx-pdb",
			"StatefulSet/web", "Pod/bare", "CronJob/nightly")
		// Metadata labels must not select a controller.
		assertInNoFormat(t, g, "Deployment/decoy")
	})
}
