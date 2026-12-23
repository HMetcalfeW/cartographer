package cmd

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// portShop is a chart as Helm renders it: the Ingress names a port that the
	// Service lacks, and the Service a port name that the Deployment lacks.
	portShop = `
---
# Source: shop/templates/service.yaml
apiVersion: v1
kind: Service
metadata:
  name: shop-api
  labels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop, app.kubernetes.io/managed-by: Helm}
spec:
  selector: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop}
  ports:
    - {port: 80, name: http, targetPort: htp}
---
# Source: shop/templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: shop-api
  labels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop, app.kubernetes.io/managed-by: Helm}
spec:
  selector:
    matchLabels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop}
  template:
    metadata:
      labels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop}
    spec:
      containers:
        - name: api
          image: api:1
          ports:
            - {containerPort: 8080, name: http}
---
# Source: shop/templates/ingress.yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: shop-api
  labels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop, app.kubernetes.io/managed-by: Helm}
spec:
  rules:
    - http:
        paths:
          - path: /
            pathType: Prefix
            backend: {service: {name: shop-api, port: {number: 8080}}}
`
	portFindings = `ERROR default/Ingress/shop-api -> default/Service/shop-api (ingressBackend): port 8080 not in input
  at %[1]s:34 (shop/templates/ingress.yaml)
ERROR default/Service/shop-api -> default/Deployment/shop-api (selector): port htp not in input
  at %[1]s:4 (shop/templates/service.yaml)
2 broken references
`
)

// wholePortShop is portShop with both ports as they are declared.
func wholePortShop() string {
	return strings.NewReplacer("targetPort: htp", "targetPort: http", "number: 8080", "number: 80").Replace(portShop)
}

func TestCheckCommand_Ports_Text(t *testing.T) {
	file := writeTestInput(t, portShop)

	code, stdout, stderr := run(t, "", "check", file)

	assert.Equal(t, exitFound, code)
	assert.Equal(t, fmt.Sprintf(portFindings, file), stdout)
	assert.Empty(t, stderr)
}

func TestCheckCommand_Ports_Present(t *testing.T) {
	code, stdout, stderr := run(t, wholePortShop(), "check", "-")

	assert.Equal(t, exitOK, code)
	assert.Empty(t, stdout)
	assert.Empty(t, stderr)
}

func TestCheckCommand_Ports_JSON(t *testing.T) {
	code, stdout, stderr := run(t, portShop, "check", "-o", "json")

	assert.Equal(t, exitFound, code, stderr)
	assert.JSONEq(t, `{
		"schemaVersion": 1,
		"findings": [
			{"from": "default/Ingress/shop-api", "to": "default/Service/shop-api", "reason": "ingressBackend", "port": "8080",
				"line": 34, "template": "shop/templates/ingress.yaml"},
			{"from": "default/Service/shop-api", "to": "default/Deployment/shop-api", "reason": "selector", "port": "htp",
				"line": 4, "template": "shop/templates/service.yaml"}
		],
		"skipped": []
	}`, stdout)
}

func TestCheckCommand_Ports_Baseline(t *testing.T) {
	baseline := filepath.Join(t.TempDir(), "baseline.json")
	code, _, stderr := run(t, portShop, "check", "-o", "json", "--out", baseline)
	require.Equal(t, exitFound, code, stderr)

	code, stdout, stderr := run(t, portShop, "check", "--baseline", baseline)

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "0 broken references; 2 skipped (2 baselined)\n", stdout)

	code, stdout, stderr = run(t, wholePortShop(), "check", "--baseline", baseline)

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "2 baseline entries no longer apply\n", stdout)
}

// An object without a namespace is compared with one that has it only when -n
// says that they are in the same one.
func TestCheckCommand_Ports_Namespace(t *testing.T) {
	input := strings.Replace(wholePortShop(), "number: 80", "number: 8080", 1)
	input = strings.Replace(input, "  name: shop-api\n", "  name: shop-api\n  namespace: shop\n", 1)

	code, stdout, stderr := run(t, input, "check")

	assert.Equal(t, exitOK, code, stderr)
	assert.Empty(t, stdout)

	code, stdout, stderr = run(t, input, "check", "-n", "shop")

	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, "ERROR shop/Ingress/shop-api -> shop/Service/shop-api (ingressBackend): port 8080 not in input\n"+
		"  at stdin:35 (shop/templates/ingress.yaml)\n1 broken reference\n", stdout)
}

// Without -n the Deployment is only a guess, so the test Pod is not blamed.
func TestCheckCommand_Ports_GuessedSource(t *testing.T) {
	const input = `apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: web}, ports: [{port: 80, targetPort: http}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: [{name: c, ports: [{name: web, containerPort: 80}]}]}}}
---
apiVersion: v1
kind: Pod
metadata: {name: test, namespace: shop, labels: {app: web}}
spec: {containers: [{name: t}]}
`

	code, stdout, stderr := run(t, input, "check")

	assert.Equal(t, exitOK, code, stderr)
	assert.Empty(t, stdout)

	code, stdout, stderr = run(t, input, "check", "-n", "shop")

	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, "ERROR shop/Service/web -> shop/Deployment/web (selector): port http not in input\n"+
		"  at stdin:1\n1 broken reference\n", stdout)
}

// The chart of "helm create" whose Deployment an operator replaces: only the
// test Pod has the labels of the Service, and it declares no port.
func TestCheckCommand_Ports_HelmTestPod(t *testing.T) {
	const chart = `apiVersion: v1
kind: Service
metadata:
  name: app
  labels: {app.kubernetes.io/name: app, app.kubernetes.io/instance: app}
spec:
  type: ClusterIP
  ports: [{port: 80, targetPort: http, protocol: TCP, name: http}]
  selector: {app.kubernetes.io/name: app, app.kubernetes.io/instance: app}
---
apiVersion: opentelemetry.io/v1beta1
kind: OpenTelemetryCollector
metadata: {name: app}
spec: {mode: deployment, config: {}}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: app}
spec:
  rules:
    - http:
        paths:
          - {path: /, pathType: Prefix, backend: {service: {name: app, port: {number: 80}}}}
---
apiVersion: v1
kind: Pod
metadata:
  name: app-test-connection
  labels: {app.kubernetes.io/name: app, app.kubernetes.io/instance: app}
  annotations: {helm.sh/hook: test}
spec:
  containers: [{name: wget, image: busybox, command: [wget], args: ["app:80"]}]
  restartPolicy: Never
`

	code, stdout, stderr := run(t, chart, "check")

	assert.Equal(t, exitOK, code, stderr)
	assert.Empty(t, stdout)
	assert.Empty(t, stderr)
}

// A StatefulSet that could not be listed may have the port.
func TestCheckCommand_Ports_ClusterUnread(t *testing.T) {
	cluster := map[string]string{
		"services": `{"apiVersion":"v1","kind":"Service","metadata":{"name":"web","namespace":"default"},` +
			`"spec":{"selector":{"app":"web"},"ports":[{"port":80,"targetPort":"http"}]}}`,
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default"},` +
			`"spec":{"template":{"metadata":{"labels":{"app":"web"}},` +
			`"spec":{"containers":[{"name":"c","ports":[{"name":"web","containerPort":80}]}]}}}}`,
	}
	tests := []struct {
		name    string
		refused []string
		code    int
		stdout  string
		stderr  string
	}{
		{
			name: "all kinds read",
			code: exitFound,
			stdout: "ERROR default/Service/web -> default/Deployment/web (selector): port http not in input\n" +
				"1 broken reference\n",
		},
		{
			name:    "StatefulSets refused",
			refused: []string{"statefulsets"},
			code:    exitOK,
			stdout:  "0 broken references; 1 skipped (1 unread)\n",
			stderr:  "warning: statefulsets.apps: forbidden\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			serveLists(t, cluster, tt.refused...)

			code, stdout, stderr := call("", "check", "--cluster")

			assert.Equal(t, tt.code, code, stderr)
			assert.Equal(t, tt.stdout, stdout)
			assert.Equal(t, tt.stderr, stderr)
		})
	}
}

// A cluster read leaves out an owned ReplicaSet, so the finding must name the
// Deployment, whose ports were removed.
func TestCheckCommand_Ports_OldReplicaSet(t *testing.T) {
	const template = `"template":{"metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"c"`
	cluster := map[string]string{
		"services": `{"apiVersion":"v1","kind":"Service","metadata":{"name":"web","namespace":"default"},` +
			`"spec":{"selector":{"app":"web"},"ports":[{"port":80,"targetPort":"http"}]}}`,
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default"},` +
			`"spec":{` + template + `}]}}}}`,
		"replicasets": `{"apiVersion":"apps/v1","kind":"ReplicaSet","metadata":{"name":"web-1","namespace":"default",` +
			`"ownerReferences":[{"apiVersion":"apps/v1","kind":"Deployment","name":"web","uid":"1"}]},` +
			`"spec":{"replicas":0,` + template + `,"ports":[{"name":"web","containerPort":80}]}]}}}}`,
	}
	isolate(t)
	serveLists(t, cluster)

	code, stdout, stderr := call("", "check", "--cluster")

	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, "ERROR default/Service/web -> default/Deployment/web (selector): port http not in input\n"+
		"1 broken reference\n", stdout)
}

func TestCheckCommand_Ports_Exclude(t *testing.T) {
	code, stdout, stderr := run(t, portShop, "check", "--exclude", "Ingress")

	assert.Equal(t, exitFound, code, stderr)
	assert.Contains(t, stdout, "port htp not in input\n  at stdin:4 (shop/templates/service.yaml)\n1 broken reference; 1 skipped (1 excluded)\n")
}

func TestCheckCommand_Ports_Help(t *testing.T) {
	const amongSeveral = "A file among several that holds no Kubernetes object gives a\nwarning instead of an error."

	code, stdout, stderr := run(t, "", "check", "--help")

	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stdout, "Find references to objects, keys and ports that the input lacks.")
	assert.Contains(t, stdout, "A key is reported when a pod reads it")
	assert.Contains(t, stdout, "CRD conversion webhook names one")
	assert.Contains(t, stdout, "a named targetPort that no pod it")
	assert.Contains(t, stdout, amongSeveral)
	assert.Contains(t, stdout, "cartographer check k8s/*.yaml")

	code, stdout, stderr = run(t, "", "analyze", "--help")

	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stdout, amongSeveral)
}
