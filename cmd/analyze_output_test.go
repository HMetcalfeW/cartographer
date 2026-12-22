package cmd

import (
	"testing"
)

const (
	loneConfigMapYAML = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: standalone
data:
  key: value
`

	similarSecretNamesYAML = `
apiVersion: v1
kind: Secret
metadata:
  name: my-app
---
apiVersion: v1
kind: Secret
metadata:
  name: my.app
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      containers:
        - name: web
          image: nginx
          envFrom:
            - secretRef:
                name: my-app
      volumes:
        - name: dotted
          secret:
            secretName: my.app
`
)

// A resource that nothing connects is not drawn.
func TestAnalyzeCommand_OrphansOmitted(t *testing.T) {
	want := resources{absent: []string{"ConfigMap/standalone"}}

	assertEveryFormat(t, loneConfigMapYAML, want, want)
}

// Names that differ only in punctuation stay two resources.
func TestAnalyzeCommand_SimilarNames(t *testing.T) {
	assertEveryFormat(t, similarSecretNamesYAML,
		resources{present: []string{"default/Deployment/web", "default/Secret/my-app", "default/Secret/my.app"}},
		resources{present: []string{"Deployment/web", "Secret/my-app", "Secret/my.app"}})
}
