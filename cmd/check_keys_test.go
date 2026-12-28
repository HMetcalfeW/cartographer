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
	// keyShop is a chart as Helm renders it: the Deployment reads a key of its
	// Secret and one of its ConfigMap that neither has.
	keyShop = `
---
# Source: shop/templates/secret.yaml
apiVersion: v1
kind: Secret
metadata:
  name: shop-api
  labels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop, app.kubernetes.io/managed-by: Helm}
type: Opaque
data:
  password: bWFya2VyLXZhbHVlLTdmM2E=
---
# Source: shop/templates/configmap.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: shop-api
  labels: {app.kubernetes.io/name: api, app.kubernetes.io/instance: shop, app.kubernetes.io/managed-by: Helm}
data:
  app.yaml: "token: marker-value-7f3a"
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
          env:
            - name: PASSWORD
              valueFrom: {secretKeyRef: {name: shop-api, key: passwrd}}
          volumeMounts:
            - {name: config, mountPath: /etc/api/app.yaml, subPath: ap.yaml}
      volumes:
        - {name: config, configMap: {name: shop-api}}
`
	keyFindings = `ERROR default/Deployment/shop-api -> default/ConfigMap/shop-api (volume): key "ap.yaml" not in input
  at %[1]s:23 (shop/templates/deployment.yaml)
ERROR default/Deployment/shop-api -> default/Secret/shop-api (env): key "passwrd" not in input
  at %[1]s:23 (shop/templates/deployment.yaml)
2 broken references
`
	secretMarker = "marker-value-7f3a"
)

// wholeKeyShop is keyShop with the two keys spelled as they are declared.
func wholeKeyShop() string {
	return strings.NewReplacer("key: passwrd", "key: password", "subPath: ap.yaml", "subPath: app.yaml").Replace(keyShop)
}

func TestCheckCommand_Keys_Text(t *testing.T) {
	file := writeTestInput(t, keyShop)

	code, stdout, stderr := run(t, "", "check", file)

	assert.Equal(t, exitFound, code)
	assert.Equal(t, fmt.Sprintf(keyFindings, file), stdout)
	assert.Empty(t, stderr)
}

func TestCheckCommand_Keys_Present(t *testing.T) {
	code, stdout, stderr := run(t, wholeKeyShop(), "check", "-")

	assert.Equal(t, exitOK, code)
	assert.Empty(t, stdout)
	assert.Empty(t, stderr)
}

func TestCheckCommand_Keys_JSON(t *testing.T) {
	code, stdout, stderr := run(t, keyShop, "check", "-o", "json")

	assert.Equal(t, exitFound, code, stderr)
	assert.JSONEq(t, `{
		"schemaVersion": 1,
		"findings": [
			{"from": "default/Deployment/shop-api", "to": "default/ConfigMap/shop-api", "reason": "volume", "key": "ap.yaml",
				"line": 23, "template": "shop/templates/deployment.yaml"},
			{"from": "default/Deployment/shop-api", "to": "default/Secret/shop-api", "reason": "env", "key": "passwrd",
				"line": 23, "template": "shop/templates/deployment.yaml"}
		],
		"skipped": []
	}`, stdout)
}

func TestCheckCommand_Keys_Baseline(t *testing.T) {
	baseline := filepath.Join(t.TempDir(), "baseline.json")
	code, _, stderr := run(t, keyShop, "check", "-o", "json", "--out", baseline)
	require.Equal(t, exitFound, code, stderr)

	code, stdout, stderr := run(t, keyShop, "check", "--baseline", baseline)

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "0 broken references; 2 skipped (2 baselined)\n", stdout)

	code, stdout, stderr = run(t, wholeKeyShop(), "check", "--baseline", baseline)

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "2 baseline entries no longer apply\n", stdout)
}

// A Deployment without a namespace is not said to read a Secret of another one,
// until -n says that it is there.
func TestCheckCommand_Keys_OwnNamespace(t *testing.T) {
	const input = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  template:
    spec:
      containers:
        - env: [{name: P, valueFrom: {secretKeyRef: {name: db-creds, key: password}}}]
---
apiVersion: v1
kind: Secret
metadata: {name: db-creds, namespace: monitoring}
data: {token: eA==}
`
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{name: "without -n", code: exitOK},
		{name: "-n of another namespace", args: []string{"-n", "shop"}, code: exitFound,
			want: "ERROR shop/Deployment/api -> shop/Secret/db-creds (env): not in input\n  at stdin:2\n" +
				"1 broken reference\n"},
		{name: "-n of the Secret", args: []string{"-n", "monitoring"}, code: exitFound,
			want: "ERROR monitoring/Deployment/api -> monitoring/Secret/db-creds (env): key \"password\" not in input\n  at stdin:2\n" +
				"1 broken reference\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, input, append([]string{"check"}, tt.args...)...)

			assert.Equal(t, tt.code, code, stderr)
			assert.Equal(t, tt.want, stdout)
			assert.Empty(t, stderr)
		})
	}
}

// A value of a Secret or ConfigMap is in no output, as text or as base64.
func TestCheckCommand_Keys_NoValues(t *testing.T) {
	const encoded = "bWFya2VyLXZhbHVlLTdmM2E"
	require.Contains(t, keyShop, secretMarker)
	require.Contains(t, keyShop, encoded)
	plain := strings.Replace(keyShop, "type: Opaque", "type: Opaque\nstringData: {extra: "+secretMarker+"}", 1)

	for _, format := range []string{formatText, formatJSON} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, plain, "check", "-v", "-o", format)

			assert.Equal(t, exitFound, code)
			assert.Contains(t, stdout, "passwrd")
			for _, value := range []string{secretMarker, encoded} {
				assert.NotContains(t, stdout, value)
				assert.NotContains(t, stderr, value)
			}
		})
	}
}
