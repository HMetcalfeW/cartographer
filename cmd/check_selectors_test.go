package cmd

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// selectorShop is a chart as Helm renders it: the selectors of the Service
	// and of the NetworkPolicy have a typo, and that of the budget is right.
	selectorShop = `
---
# Source: shop/templates/service.yaml
apiVersion: v1
kind: Service
metadata:
  name: shop-api
  labels: {app.kubernetes.io/name: api, app.kubernetes.io/managed-by: Helm}
spec:
  selector: {app.kubernetes.io/name: apl, app.kubernetes.io/instance: shop}
---
# Source: shop/templates/networkpolicy.yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: shop-api}
spec:
  podSelector:
    matchLabels: {app.kubernetes.io/name: apl}
---
# Source: shop/templates/pdb.yaml
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: shop-api}
spec:
  selector:
    matchLabels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop}
---
# Source: shop/templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata: {name: shop-api}
spec:
  selector:
    matchLabels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop}
  template:
    metadata:
      labels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop}
    spec:
      containers:
        - {name: api, image: "api:1"}
`
	policyWarn  = "WARN default/NetworkPolicy/shop-api -> app.kubernetes.io/name=apl: selects no pods in the input\n"
	serviceWarn = "WARN default/Service/shop-api -> app.kubernetes.io/instance=shop,app.kubernetes.io/name=apl: " +
		"selects no pods in the input\n"
)

func TestCheckCommand_Selectors_Text(t *testing.T) {
	t.Run("two", func(t *testing.T) {
		file := writeTestInput(t, selectorShop)

		code, stdout, stderr := run(t, "", "check", file, "--selectors")

		assert.Equal(t, exitFound, code)
		assert.Equal(t, policyWarn+"  at "+file+":13 (shop/templates/networkpolicy.yaml)\n"+
			serviceWarn+"  at "+file+":4 (shop/templates/service.yaml)\n"+
			"0 broken references; 2 empty selectors\n", stdout)
		assert.Empty(t, stderr)
	})

	t.Run("one", func(t *testing.T) {
		code, stdout, stderr := run(t, selectorShop, "check", "-", "--selectors", "--exclude", "NetworkPolicy")

		assert.Equal(t, exitFound, code, stderr)
		assert.Equal(t, serviceWarn+"  at stdin:4 (shop/templates/service.yaml)\n"+
			"0 broken references; 1 empty selector; 1 skipped (1 excluded)\n", stdout)
	})

	t.Run("none", func(t *testing.T) {
		code, stdout, stderr := run(t, strings.ReplaceAll(selectorShop, "apl", "api"), "check", "--selectors")

		assert.Equal(t, exitOK, code, stderr)
		assert.Empty(t, stdout)
		assert.Empty(t, stderr)
	})
}

func TestCheckCommand_Selectors_Off(t *testing.T) {
	for name, args := range map[string][]string{
		"by default":   {"check"},
		"set to false": {"check", "--selectors=false"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := run(t, selectorShop, args...)

			assert.Equal(t, exitOK, code, stderr)
			assert.Empty(t, stdout)
			assert.Empty(t, stderr)
		})
	}
}

func TestCheckCommand_Selectors_JSON(t *testing.T) {
	code, stdout, stderr := run(t, selectorShop, "check", "--selectors", "-o", "json")

	assert.Equal(t, exitFound, code, stderr)
	assert.JSONEq(t, `{
		"schemaVersion": 1,
		"findings": [
			{"from": "default/NetworkPolicy/shop-api", "to": "app.kubernetes.io/name=apl", "reason": "emptySelector",
				"line": 13, "template": "shop/templates/networkpolicy.yaml"},
			{"from": "default/Service/shop-api", "to": "app.kubernetes.io/instance=shop,app.kubernetes.io/name=apl",
				"reason": "emptySelector", "line": 4, "template": "shop/templates/service.yaml"}
		],
		"skipped": []
	}`, stdout)
}

func TestCheckCommand_Selectors_GitHub(t *testing.T) {
	const (
		policy = "selects no pods in the input; at shop.yaml:13 (shop/templates/networkpolicy.yaml)\n"
		svc    = "selects no pods in the input; at shop.yaml:4 (shop/templates/service.yaml)\n"
	)
	t.Chdir(t.TempDir())
	writeFile(t, "shop.yaml", selectorShop)

	code, stdout, stderr := run(t, "", "check", "shop.yaml", "--selectors", "-o", "github")

	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, "::warning file=shop.yaml,line=13,title=cartographer::"+
		"default/NetworkPolicy/shop-api -> app.kubernetes.io/name=apl: "+policy+
		"::warning file=shop.yaml,line=4,title=cartographer::"+
		"default/Service/shop-api -> app.kubernetes.io/instance=shop,app.kubernetes.io/name=apl: "+svc+
		"0 broken references; 2 empty selectors\n", stdout)
	assert.Empty(t, stderr)

	code, stdout, stderr = run(t, strings.ReplaceAll(selectorShop, "apl", "api"), "check", "--selectors", "-o", "github")

	assert.Equal(t, exitOK, code, stderr)
	assert.Empty(t, stdout)
}

func TestCheckCommand_Selectors_Baseline(t *testing.T) {
	baseline := filepath.Join(t.TempDir(), "baseline.json")
	code, _, stderr := run(t, selectorShop, "check", "--selectors", "-o", "json", "--out", baseline)
	require.Equal(t, exitFound, code, stderr)

	code, stdout, stderr := run(t, selectorShop, "check", "--selectors", "--baseline", baseline)

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "0 broken references; 2 skipped (2 baselined)\n", stdout)

	code, stdout, stderr = run(t, selectorShop, "check", "--baseline", baseline)

	assert.Equal(t, exitOK, code, stderr)
	assert.Empty(t, stdout)

	code, stdout, stderr = run(t, strings.ReplaceAll(selectorShop, "apl", "api"),
		"check", "--selectors", "--baseline", baseline)

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "2 baseline entries no longer apply\n", stdout)
}

// clusterSelector is a Service that selects no pod of a list.
const clusterSelector = `{"apiVersion":"v1","kind":"Service","metadata":{"name":"db","namespace":"default"},` +
	`"spec":{"selector":{"app":"db"}}}`

// A StatefulSet that could not be listed may have the label.
func TestCheckCommand_Selectors_ClusterUnread(t *testing.T) {
	cluster := map[string]string{
		"services": clusterSelector,
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default"},` +
			`"spec":{"template":{"metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"c"}]}}}}`,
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
			stdout: "WARN default/Service/db -> app=db: selects no pods in the input\n" +
				"0 broken references; 1 empty selector\n",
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

			code, stdout, stderr := call("", "check", "--cluster", "--selectors")

			assert.Equal(t, tt.code, code, stderr)
			assert.Equal(t, tt.stdout, stdout)
			assert.Equal(t, tt.stderr, stderr)
		})
	}
}

// Only a read of the whole cluster says that a namespace has no pods.
func TestCheckCommand_Selectors_ClusterWithoutPods(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		code   int
		stdout string
	}{
		{
			name: "all namespaces",
			args: []string{"--cluster", "-A"},
			code: exitFound,
			stdout: "WARN default/Service/db -> app=db: selects no pods in the input\n" +
				"0 broken references; 1 empty selector\n",
		},
		{
			name:   "one namespace",
			args:   []string{"--cluster"},
			code:   exitOK,
			stdout: "0 broken references; 1 skipped (1 external)\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			serveLists(t, map[string]string{"services": clusterSelector})

			code, stdout, stderr := call("", append([]string{"check", "--selectors"}, tt.args...)...)

			assert.Equal(t, tt.code, code, stderr)
			assert.Equal(t, tt.stdout, stdout)
			assert.Empty(t, stderr)
		})
	}
}

// The label of a per-pod Service is one that the StatefulSet controller sets.
func TestCheckCommand_Selectors_PodName(t *testing.T) {
	const kafka = `
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: kafka}
spec:
  serviceName: kafka
  selector: {matchLabels: {app: kafka}}
  template:
    metadata: {labels: {app: kafka}}
    spec: {containers: [{name: kafka, image: "kafka:1"}]}
---
apiVersion: v1
kind: Service
metadata: {name: kafka}
spec: {clusterIP: None, selector: {app: kafka}}
---
apiVersion: v1
kind: Service
metadata: {name: kafka-0-external}
spec:
  type: LoadBalancer
  ports: [{port: 9094}]
  selector: {app: kafka, statefulset.kubernetes.io/pod-name: kafka-0}
`

	code, stdout, stderr := run(t, kafka, "check", "--selectors")

	assert.Equal(t, exitOK, code, stderr)
	assert.Empty(t, stdout)
	assert.Empty(t, stderr)
}

func TestCheckCommand_Selectors_UnreadableLabels(t *testing.T) {
	const badLabels = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  template:
    metadata: {labels: {app: api, version: 1.2}}
    spec: {containers: [{name: api, image: "api:1"}]}
---
apiVersion: v1
kind: Service
metadata: {name: api}
spec: {selector: {app: api}}
`

	code, stdout, stderr := run(t, badLabels, "check", "--selectors")

	assert.Equal(t, exitOK, code, stderr)
	assert.Empty(t, stdout)
	assert.Equal(t, 1, strings.Count(stderr, "Ignoring pod labels that are not a string map"), stderr)
	assert.Equal(t, 1, strings.Count(stderr, "\n"), stderr)
}

func TestCheckCommand_Selectors_Help(t *testing.T) {
	code, stdout, stderr := run(t, "", "check", "--help")

	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stdout, "With --selectors, it also reports")
	assert.Contains(t, stdout, "unless --cluster -A read the whole cluster.")
	assert.Contains(t, stdout, "such as statefulset.kubernetes.io/pod-name, is not\nchecked.")
	assert.Contains(t, stdout, "cartographer check ./manifests --selectors")
	assert.Contains(t, stdout, "Also report selectors that match no pods")
}
