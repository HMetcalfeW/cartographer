package cmd

import "testing"

const (
	// ruleRowsYAML names something through each field that one of these rules
	// reads: the old serviceAccount, a volume Secret, a resource claim template,
	// an attributes class and a mirror backend.
	ruleRowsYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec:
  template:
    spec:
      serviceAccount: old-account
      resourceClaims: [{name: gpu, resourceClaimTemplateName: one-gpu}]
      volumes:
        - name: share
          azureFile: {secretName: azure-key, shareName: s}
        - name: block
          rbd: {monitors: [m], image: i, secretRef: {name: rbd-key}}
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: data, namespace: shop}
spec: {volumeAttributesClassName: gold}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: web, namespace: shop}
spec:
  rules:
    - filters:
        - type: RequestMirror
          requestMirror: {backendRef: {name: shadow, port: 80}}
`
)

func TestAnalyzeCommand_RuleRows(t *testing.T) {
	assertEveryFormat(t, ruleRowsYAML,
		resources{present: []string{
			"shop/ServiceAccount/old-account", "shop/ResourceClaimTemplate/one-gpu",
			"shop/Secret/azure-key", "shop/Secret/rbd-key",
			"VolumeAttributesClass/gold", "shop/Service/shadow",
		}},
		resources{present: []string{
			"ServiceAccount/old-account", "ResourceClaimTemplate/one-gpu",
			"Secret/azure-key", "Secret/rbd-key",
			"VolumeAttributesClass/gold", "Service/shadow",
		}},
	)
}
