package cmd

import (
	"testing"
)

// selectorTemplateYAML follows the StatefulSet tutorial: only the pod template
// carries labels, a headless Service selects them, and a default-deny
// NetworkPolicy selects every pod source, including the unlabelled Job.
const selectorTemplateYAML = `
apiVersion: v1
kind: Service
metadata:
  name: nginx
spec:
  clusterIP: None
  selector:
    app: nginx
  ports:
    - port: 80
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
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: default-deny
spec:
  podSelector: {}
  policyTypes:
    - Ingress
---
apiVersion: batch/v1
kind: Job
metadata:
  name: migrate
spec:
  template:
    spec:
      restartPolicy: Never
      containers:
        - name: migrate
          image: busybox
`

// Each selector reaches pods through the template, the only place with labels.
func TestAnalyzeCommand_PodTemplateSelectors(t *testing.T) {
	assertEveryFormat(t, selectorTemplateYAML,
		resources{present: []string{
			"default/Service/nginx", "default/StatefulSet/web",
			"default/NetworkPolicy/default-deny", "default/Job/migrate",
		}},
		resources{present: []string{
			"Service/nginx", "StatefulSet/web", "NetworkPolicy/default-deny", "Job/migrate",
		}})
}
