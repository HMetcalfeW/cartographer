package cmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// multiResourceYAML provides a realistic manifest with edges for integration tests.
const multiResourceYAML = `
apiVersion: v1
kind: Secret
metadata:
  name: db-creds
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
      containers:
        - name: web
          image: nginx
          env:
            - name: DB_PASS
              valueFrom:
                secretKeyRef:
                  name: db-creds
                  key: password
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
`

// writeTestInput creates a temp YAML file and returns its path. The caller
// must defer removal.
func writeTestInput(t *testing.T, content string) string {
	t.Helper()
	f, err := os.CreateTemp("", "analyze-test-*.yaml")
	require.NoError(t, err)
	_, err = f.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, f.Close())
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	return f.Name()
}

// tempOutputPath returns a path for a temp output file. The caller should
// defer removal.
func tempOutputPath(t *testing.T, pattern string) string {
	t.Helper()
	f, err := os.CreateTemp("", pattern)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	return f.Name()
}

func graphvizAvailable() bool {
	_, err := exec.LookPath("dot")
	return err == nil
}

func TestAnalyzeCommand_WithInput(t *testing.T) {
	inputPath := writeTestInput(t, `
apiVersion: v1
kind: Pod
metadata:
  name: test-pod
`)

	code, _, stderr := run(t, "", "analyze", inputPath)

	assert.Equal(t, 0, code, stderr)
}

// Each format goes to stdout or to the file named; an image only to a file.
func TestAnalyzeCommand_Formats(t *testing.T) {
	ids := resources{present: []string{"default/Deployment/web", "default/Service/web-svc", "default/Secret/db-creds"}}
	drawn := resources{present: []string{"Deployment/web", "Service/web-svc", "Secret/db-creds"}}

	tests := []struct {
		format string
		toFile bool
	}{
		{format: "dot"},
		{format: "dot", toFile: true},
		{format: "mermaid"},
		{format: "mermaid", toFile: true},
		{format: "json"},
		{format: "json", toFile: true},
		{format: "png", toFile: true},
		{format: "svg", toFile: true},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s file=%t", tt.format, tt.toFile), func(t *testing.T) {
			output := analyze(t, multiResourceYAML, tt.format, tt.toFile)

			switch tt.format {
			case "png":
			case "json":
				assertNamed(t, output, ids)
			default:
				assertNamed(t, output, drawn)
			}
		})
	}
}

// matchExpressionsYAML provides a manifest exercising matchExpressions for CLI integration tests.
const matchExpressionsYAML = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  labels:
    app.kubernetes.io/name: myapp
    app.kubernetes.io/component: frontend
    env: prod
spec:
  template:
    metadata:
      labels:
        app.kubernetes.io/name: myapp
        app.kubernetes.io/component: frontend
        env: prod
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  labels:
    app.kubernetes.io/name: myapp
    app.kubernetes.io/component: backend
    env: prod
spec:
  template:
    metadata:
      labels:
        app.kubernetes.io/name: myapp
        app.kubernetes.io/component: backend
        env: prod
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: worker
  labels:
    app.kubernetes.io/name: myapp
    app.kubernetes.io/component: worker
    env: staging
spec:
  template:
    metadata:
      labels:
        app.kubernetes.io/name: myapp
        app.kubernetes.io/component: worker
        env: staging
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: prod-only
spec:
  podSelector:
    matchExpressions:
      - key: env
        operator: In
        values: [prod]
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: backend-pdb
spec:
  minAvailable: 1
  selector:
    matchLabels:
      app.kubernetes.io/component: backend
    matchExpressions:
      - key: env
        operator: NotIn
        values: [staging]
`

// worker is env=staging, so neither In [prod] nor NotIn [staging] selects it.
func TestAnalyzeCommand_MatchExpressions(t *testing.T) {
	assertEveryFormat(t, matchExpressionsYAML,
		resources{
			present: []string{
				"default/NetworkPolicy/prod-only", "default/PodDisruptionBudget/backend-pdb",
				"default/Deployment/web", "default/Deployment/api",
			},
			absent: []string{"Deployment/worker"},
		},
		resources{
			present: []string{
				"NetworkPolicy/prod-only", "PodDisruptionBudget/backend-pdb", "Deployment/web", "Deployment/api",
			},
			absent: []string{"Deployment/worker"},
		})
}

// rbacYAML provides a manifest exercising RBAC resources for CLI integration tests.
const rbacYAML = `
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
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: cluster-reader
rules:
  - apiGroups: [""]
    resources: ["nodes"]
    verbs: ["get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: cluster-binding
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: cluster-reader
subjects:
  - kind: ServiceAccount
    name: app-sa
`

func TestAnalyzeCommand_RBAC(t *testing.T) {
	assertEveryFormat(t, rbacYAML,
		resources{present: []string{
			"default/RoleBinding/app-binding", "default/Role/app-role", "default/ServiceAccount/app-sa",
			"ClusterRoleBinding/cluster-binding", "ClusterRole/cluster-reader",
		}},
		resources{present: []string{
			"RoleBinding/app-binding", "Role/app-role", "ServiceAccount/app-sa",
			"ClusterRoleBinding/cluster-binding", "ClusterRole/cluster-reader",
		}})
}

// clusteringYAML has resources of several categories.
const clusteringYAML = `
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
          env:
            - name: DB_PASS
              valueFrom:
                secretKeyRef:
                  name: db-creds
                  key: password
---
apiVersion: v1
kind: Secret
metadata:
  name: db-creds
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: app-sa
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
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: app-role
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
  minReplicas: 1
  maxReplicas: 5
`

func TestAnalyzeCommand_Clustering(t *testing.T) {
	assertEveryFormat(t, clusteringYAML,
		resources{present: []string{
			"default/Deployment/web", "default/Secret/db-creds", "default/ServiceAccount/app-sa",
			"default/Service/web-svc", "default/Role/app-role", "default/RoleBinding/app-binding",
			"default/HorizontalPodAutoscaler/web-hpa",
		}},
		resources{present: []string{
			"Deployment/web", "Secret/db-creds", "ServiceAccount/app-sa", "Service/web-svc", "Role/app-role",
			"RoleBinding/app-binding", "HorizontalPodAutoscaler/web-hpa",
		}})
}

func TestAnalyzeCommand_FilterExcludesKinds(t *testing.T) {
	configPath := writeTestInput(t, "exclude:\n  kinds: [Service]\n")

	output := analyze(t, multiResourceYAML, "json", false,
		"--config", configPath, "--cluster=false", "--all-namespaces=false", "--output-file", "")

	assertNamed(t, output, resources{
		present: []string{"default/Deployment/web", "default/Secret/db-creds"},
		absent:  []string{"default/Service/web-svc"},
	})
}

func TestAnalyzeCommand_FilterExcludesNames(t *testing.T) {
	configPath := writeTestInput(t, "exclude:\n  names: [web-svc]\n")

	output := analyze(t, multiResourceYAML, "json", false,
		"--config", configPath, "--cluster=false", "--all-namespaces=false", "--output-file", "")

	assertNamed(t, output, resources{
		present: []string{"default/Deployment/web", "default/Secret/db-creds"},
		absent:  []string{"default/Service/web-svc"},
	})
}

// listInputYAML mimics `kubectl get deploy,cm -o yaml`: a single kind: List
// whose Deployment references a ConfigMap through envFrom.
const listInputYAML = `
apiVersion: v1
kind: List
metadata:
  resourceVersion: ""
items:
  - apiVersion: apps/v1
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
                - configMapRef:
                    name: web-config
  - apiVersion: v1
    kind: ConfigMap
    metadata:
      name: web-config
    data:
      key: value
`

// brokenSecondDocYAML has a valid first document and an unparseable second.
const brokenSecondDocYAML = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: ok
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: [unclosed
`

// The List's items are resources; the List is not.
func TestAnalyzeCommand_ListInput(t *testing.T) {
	assertEveryFormat(t, listInputYAML,
		resources{
			present: []string{"default/Deployment/web", "default/ConfigMap/web-config"},
			absent:  []string{"List/"},
		},
		resources{
			present: []string{"Deployment/web", "ConfigMap/web-config"},
			absent:  []string{"List/"},
		})
}

func TestAnalyzeCommand_HelmFlagsRemoved(t *testing.T) {
	tests := []struct {
		arg     string
		wantErr string
	}{
		{"--chart", "unknown flag: --chart"},
		{"--values", "unknown flag: --values"},
		{"--release", "unknown flag: --release"},
		{"--version", "unknown flag: --version"},
		{"-c", "unknown shorthand flag: 'c' in -c"},
		{"--input", "unknown flag: --input"},
		{"-i", "unknown shorthand flag: 'i' in -i"},
		{"-l", "unknown shorthand flag: 'l' in -l"},
	}

	for _, tt := range tests {
		t.Run(tt.arg, func(t *testing.T) {
			code, _, stderr := run(t, "", "analyze", tt.arg, "value")

			assert.Equal(t, 2, code)
			assert.Equal(t, "Error: "+tt.wantErr+"\n"+usageHint, stderr)
		})
	}
}

// helmTemplateYAML is shaped like `helm template` output: a "# Source:" comment
// heads each document, and a template that rendered nothing leaves only that.
const helmTemplateYAML = `---
# Source: demo/templates/serviceaccount.yaml
---
# Source: demo/templates/secret.yaml
apiVersion: v1
kind: Secret
metadata:
  name: rel-demo
---
# Source: demo/templates/unused-secret.yaml
apiVersion: v1
kind: Secret
metadata:
  name: rel-demo-unused
---
# Source: demo/templates/service.yaml
apiVersion: v1
kind: Service
metadata:
  name: rel-demo
spec:
  selector:
    app.kubernetes.io/instance: rel
  ports:
    - port: 80
---
# Source: demo/templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: rel-demo
spec:
  selector:
    matchLabels:
      app.kubernetes.io/instance: rel
  template:
    metadata:
      labels:
        app.kubernetes.io/instance: rel
    spec:
      containers:
        - name: demo
          image: nginx
          envFrom:
            - secretRef:
                name: rel-demo
`

// Neither the "# Source:" comments nor the unused Secret is drawn.
func TestAnalyzeCommand_HelmTemplateInput(t *testing.T) {
	absent := []string{"rel-demo-unused", "Source"}

	assertEveryFormat(t, helmTemplateYAML,
		resources{
			present: []string{
				"default/Deployment/rel-demo", "default/Secret/rel-demo", "default/Service/rel-demo",
			},
			absent: absent,
		},
		resources{
			present: []string{"Deployment/rel-demo", "Secret/rel-demo", "Service/rel-demo"},
			absent:  absent,
		},
		"--cluster=false", "--all-namespaces=false")
}

// Text on stdout ends with a newline that a file does not get.
func TestAnalyzeCommand_OutputFileNewline(t *testing.T) {
	for _, format := range []string{"dot", "mermaid", "json"} {
		t.Run(format, func(t *testing.T) {
			stdout := analyze(t, multiResourceYAML, format, false)
			file := analyze(t, multiResourceYAML, format, true)

			assert.Equal(t, string(file)+"\n", string(stdout))
		})
	}
}

// TestAnalyzeCommand_ProcessStdin runs the built command as a subprocess, so
// that stdin is a real file descriptor.
func TestAnalyzeCommand_ProcessStdin(t *testing.T) {
	workDir := t.TempDir()
	binary := filepath.Join(workDir, "cartographer")
	out, err := exec.Command("go", "build", "-o", binary, "github.com/HMetcalfeW/cartographer").CombinedOutput()
	require.NoError(t, err, string(out))

	run := func(t *testing.T, stdin io.Reader, args ...string) (string, string, error) {
		t.Helper()
		command := exec.Command(binary, append([]string{"analyze"}, args...)...)
		command.Dir = workDir
		command.Env = append(os.Environ(), "HOME="+workDir)
		command.Stdin = stdin
		var stdout, stderr bytes.Buffer
		command.Stdout = &stdout
		command.Stderr = &stderr
		err := command.Run()
		return stdout.String(), stderr.String(), err
	}

	want := resources{present: []string{"Deployment/rel-demo", "Secret/rel-demo"}}

	for name, args := range map[string][]string{"no argument": nil, "dash": {"-"}, "device path": {"/dev/stdin"}} {
		t.Run("pipe with "+name, func(t *testing.T) {
			stdout, stderr, err := run(t, strings.NewReader(helmTemplateYAML), args...)
			require.NoError(t, err, stderr)
			assertOpening(t, "dot", []byte(stdout))
			assertNamed(t, []byte(stdout), want)
		})
	}

	t.Run("redirected file", func(t *testing.T) {
		file, err := os.Open(writeTestInput(t, helmTemplateYAML))
		require.NoError(t, err)
		t.Cleanup(func() { _ = file.Close() })

		stdout, stderr, err := run(t, file)
		require.NoError(t, err, stderr)
		assertOpening(t, "dot", []byte(stdout))
		assertNamed(t, []byte(stdout), want)
	})

	// exec gives a nil Stdin the null device, which is not a terminal.
	t.Run("null device is empty input", func(t *testing.T) {
		stdout, stderr, err := run(t, nil)
		require.Error(t, err)
		assert.Equal(t, "Error: stdin was empty\n", stderr)
		assert.Empty(t, stdout)
	})

	t.Run("output file is the process's stdout", func(t *testing.T) {
		stdout, stderr, err := run(t, strings.NewReader(helmTemplateYAML), "--output-file", "/dev/stdout")
		require.NoError(t, err, stderr)
		assertNamed(t, []byte(stdout), want)
	})

	t.Run("stdout carries only the graph", func(t *testing.T) {
		stdout, stderr, err := run(t, strings.NewReader(helmTemplateYAML), "--output-format", "json")
		require.NoError(t, err, stderr)

		assertOpening(t, "json", []byte(stdout))
		assertNamed(t, []byte(stdout), resources{present: []string{
			"default/Deployment/rel-demo", "default/Secret/rel-demo", "default/Service/rel-demo",
		}})
	})

	t.Run("malformed input fails", func(t *testing.T) {
		stdout, stderr, err := run(t, strings.NewReader(brokenSecondDocYAML))
		require.Error(t, err)
		assert.Contains(t, stderr, "failed to parse YAML content")
		assert.Empty(t, stdout)
	})
}
