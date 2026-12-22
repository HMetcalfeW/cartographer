package cmd

import (
	"slices"
	"testing"
)

// excludeNamesYAML pairs each object to be excluded with one of another kind
// that shares its name (Service and Deployment "web") or matches its glob
// (the RoleBinding).
const excludeNamesYAML = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  template:
    metadata:
      labels:
        app: web
    spec:
      containers:
        - name: web
          image: nginx
          envFrom:
            - configMapRef:
                name: app-config
---
apiVersion: v1
kind: Service
metadata:
  name: web
spec:
  selector:
    app: web
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: system:node
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: system:node
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: system:reader
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: system:reader
`

const excludeNamesConfig = `
exclude:
  names:
    - Service/web
    - ClusterRoleBinding/system:*
`

var (
	keptNames = []string{
		"ConfigMap/app-config",
		"Deployment/web",
		"Role/system:reader",
		"RoleBinding/system:reader",
	}
	// ClusterRole/system:node is drawn only for the excluded binding's sake.
	excludedNames = []string{
		"Service/web",
		"ClusterRoleBinding/system:node",
		"ClusterRole/system:node",
	}

	// JSON has IDs, which keep the namespace that a diagram of one leaves out.
	keptIDs = []string{
		"default/ConfigMap/app-config",
		"default/Deployment/web",
		"default/Role/system:reader",
		"default/RoleBinding/system:reader",
	}
	excludedIDs = []string{
		"default/Service/web",
		"ClusterRoleBinding/system:node",
		"ClusterRole/system:node",
	}
)

func TestAnalyzeCommand_ExcludeNames(t *testing.T) {
	assertEveryFormat(t, excludeNamesYAML,
		resources{present: keptIDs, absent: excludedIDs},
		resources{present: keptNames, absent: excludedNames},
		"--config", writeTestInput(t, excludeNamesConfig))
}

// Without the entries the excluded objects are drawn, so their absence above
// is the filter's doing.
func TestAnalyzeCommand_ExcludeNames_Unfiltered(t *testing.T) {
	assertEveryFormat(t, excludeNamesYAML,
		resources{present: slices.Concat(keptIDs, excludedIDs)},
		resources{present: slices.Concat(keptNames, excludedNames)},
		"--config", writeTestInput(t, "exclude:\n  names: []\n"))
}
