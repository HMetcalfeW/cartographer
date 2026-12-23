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
		code, stdout, stderr := run(t, "", "check", writeTestInput(t, selectorShop), "--selectors")

		assert.Equal(t, exitFound, code)
		assert.Equal(t, policyWarn+serviceWarn+"0 broken references; 2 empty selectors\n", stdout)
		assert.Empty(t, stderr)
	})

	t.Run("one", func(t *testing.T) {
		code, stdout, stderr := run(t, selectorShop, "check", "-", "--selectors", "--exclude", "NetworkPolicy")

		assert.Equal(t, exitFound, code, stderr)
		assert.Equal(t, serviceWarn+"0 broken references; 1 empty selector; 1 skipped (1 excluded)\n", stdout)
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
			{"from": "default/NetworkPolicy/shop-api", "to": "app.kubernetes.io/name=apl", "reason": "emptySelector"},
			{"from": "default/Service/shop-api", "to": "app.kubernetes.io/instance=shop,app.kubernetes.io/name=apl",
				"reason": "emptySelector"}
		],
		"skipped": []
	}`, stdout)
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

func TestCheckCommand_Selectors_Help(t *testing.T) {
	code, stdout, stderr := run(t, "", "check", "--help")

	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stdout, "With --selectors, it also reports")
	assert.Contains(t, stdout, "cartographer check ./manifests --selectors")
	assert.Contains(t, stdout, "Also report selectors that match no pods")
}
