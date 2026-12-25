package cmd

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// whyShop is the manifest behind the sample of why in the plan.
	whyShop = `
apiVersion: v1
kind: Secret
metadata: {name: db-creds}
---
apiVersion: v1
kind: Secret
metadata: {name: unused}
---
apiVersion: batch/v1
kind: CronJob
metadata: {name: backup}
spec:
  jobTemplate:
    spec:
      template:
        spec:
          containers:
            - name: c
              image: i:1
              envFrom: [{secretRef: {name: db-creds}}]
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  template:
    metadata:
      labels: {app: api}
    spec:
      containers:
        - name: c
          image: i:1
          env:
            - name: PASSWORD
              valueFrom: {secretKeyRef: {name: db-creds, key: password}}
---
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata: {name: api}
spec:
  scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: api}
---
apiVersion: v1
kind: Service
metadata: {name: api}
spec:
  selector: {app: api}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: shop}
spec:
  rules:
    - http:
        paths:
          - path: /
            pathType: Prefix
            backend: {service: {name: api, port: {number: 80}}}
`
	// whyJobs has two objects that share a generateName, and one Secret for each.
	whyJobs = `
apiVersion: batch/v1
kind: Job
metadata: {generateName: mig-}
spec:
  template:
    spec:
      containers: [{name: c, image: i:1, envFrom: [{secretRef: {name: first}}]}]
---
apiVersion: batch/v1
kind: Job
metadata: {generateName: mig-}
spec:
  template:
    spec:
      containers: [{name: c, image: i:1, envFrom: [{secretRef: {name: second}}]}]
`
	// whyTwoNamespaces has a binding in one namespace to an account in another,
	// and a path that stays in one.
	whyTwoNamespaces = `
apiVersion: v1
kind: ServiceAccount
metadata: {name: app, namespace: shop}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: ops-read, namespace: ops}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: app, namespace: shop}]
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec:
  template:
    spec:
      serviceAccountName: app
      containers: [{name: c, image: i:1}]
`
	// whyCycle is a StatefulSet and its headless Service, which point at each
	// other.
	whyCycle = `
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: db}
spec:
  serviceName: db
  template:
    metadata:
      labels: {app: db}
    spec:
      containers: [{name: c, image: i:1}]
---
apiVersion: v1
kind: Service
metadata: {name: db}
spec:
  clusterIP: None
  selector: {app: db}
`
)

// treeNames returns the node of each line of a tree, in order.
func treeNames(tree string) []string {
	var names []string
	for line := range strings.SplitSeq(tree, "\n") {
		fields := strings.Fields(strings.TrimLeft(line, "├└│─ "))
		if len(fields) > 0 && strings.Contains(fields[0], "/") {
			names = append(names, fields[0])
		}
	}
	return names
}

// assertWhy runs "why args" and asserts that it answers on stdout.
func assertWhy(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	code, stdout, stderr := run(t, stdin, append([]string{"why"}, args...)...)

	require.Equal(t, exitOK, code, stderr)
	assert.Empty(t, stderr)
	return stdout
}

// assertWhyError asserts that "why args" exits 2 with message and no answer.
func assertWhyError(t *testing.T, stdin, message string, args ...string) string {
	t.Helper()
	code, stdout, stderr := run(t, stdin, append([]string{"why"}, args...)...)

	assert.Equal(t, exitError, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, message)
	return stderr
}

func TestWhyCommand_Dependents(t *testing.T) {
	t.Run("one target", func(t *testing.T) {
		assert.Equal(t, `Secret/db-creds
├─ CronJob/backup                  envFrom
└─ Deployment/api                  env
   ├─ HorizontalPodAutoscaler/api  scaleTargetRef
   └─ Service/api                  selector
      └─ Ingress/shop              ingressBackend
`, assertWhy(t, whyShop, "Secret/db-creds"))
	})

	t.Run("nothing that the target needs", func(t *testing.T) {
		got := treeNames(assertWhy(t, whyShop, "Service/api"))

		assert.Equal(t, []string{"Service/api", "Ingress/shop"}, got)
	})

	t.Run("a glob that matches two", func(t *testing.T) {
		got := treeNames(assertWhy(t, whyJobs, "Secret/*"))

		assert.Equal(t, []string{"Secret/first", "Job/mig-*", "Secret/second", "Job/mig-*(2)"}, got)
	})

	t.Run("a target that the input only refers to", func(t *testing.T) {
		out := assertWhy(t, whyJobs, "Secret/first")

		assert.Contains(t, out, "Secret/first (not in input)")
		assert.Equal(t, []string{"Secret/first", "Job/mig-*"}, treeNames(out))
	})

	t.Run("nothing depends on it", func(t *testing.T) {
		assert.Equal(t, "nothing in the input depends on default/Secret/unused\n",
			assertWhy(t, whyShop, "Secret/unused"))
	})

	t.Run("nothing depends on any match", func(t *testing.T) {
		assert.Equal(t, "nothing in the input depends on default/ConfigMap/one\n"+
			"nothing in the input depends on default/ConfigMap/two\n",
			assertWhy(t, "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: two}\n---\n"+
				"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: one}\n", "ConfigMap/*"))
	})

	t.Run("something depends on one of the matches", func(t *testing.T) {
		out := assertWhy(t, whyShop, "Secret/*")

		assert.NotContains(t, out, "nothing in the input")
		assert.Contains(t, treeNames(out), "Secret/unused")
		assert.Contains(t, treeNames(out), "CronJob/backup")
	})

	t.Run("a cycle ends", func(t *testing.T) {
		out := assertWhy(t, whyCycle, "Service/db")

		assert.Equal(t, []string{"Service/db", "StatefulSet/db", "Service/db"}, treeNames(out))
		assert.Contains(t, out, "(*) shown above")
	})

	t.Run("-n places objects that name no namespace", func(t *testing.T) {
		got := treeNames(assertWhy(t, whyShop, "shop/Secret/db-creds", "-n", "shop"))

		assert.Contains(t, got, "Deployment/api")
	})

	t.Run("quiet keeps the answer", func(t *testing.T) {
		assert.Equal(t, []string{"Secret/first", "Job/mig-*"}, treeNames(assertWhy(t, whyJobs, "Secret/first", "-q")))
		assert.Equal(t, "nothing in the input depends on default/Secret/unused\n",
			assertWhy(t, whyShop, "Secret/unused", "-q"))
	})
}

func TestWhyCommand_Path(t *testing.T) {
	t.Run("from SOURCE to TARGET", func(t *testing.T) {
		got := assertWhy(t, whyShop, "Secret/db-creds", "Ingress/shop")

		assert.Equal(t, []string{"Ingress/shop", "Service/api", "Deployment/api", "Secret/db-creds"}, treeNames(got))
		assert.Contains(t, got, "ingressBackend")
		assert.Contains(t, got, "selector")
		assert.Contains(t, got, "env")
	})

	noPath := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "against the direction of the links",
			args: []string{"Ingress/shop", "Secret/db-creds"},
			want: "no path from default/Secret/db-creds to default/Ingress/shop\n",
		},
		{
			name: "quiet keeps the answer",
			args: []string{"Secret/unused", "Ingress/shop", "-q"},
			want: "no path from default/Ingress/shop to default/Secret/unused\n",
		},
		{
			name: "through an excluded object",
			args: []string{"Secret/db-creds", "Ingress/shop", "--exclude", "Deployment"},
			want: "no path from default/Ingress/shop to default/Secret/db-creds" +
				" except through excluded resources; --exclude '' shows it\n",
		},
		{
			name: "none, and something else excluded",
			args: []string{"Secret/unused", "Ingress/shop", "--exclude", "Deployment"},
			want: "no path from default/Ingress/shop to default/Secret/unused\n",
		},
	}
	for _, tt := range noPath {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, whyShop, append([]string{"why"}, tt.args...)...)

			assert.Equal(t, exitFound, code)
			assert.Empty(t, stdout)
			assert.Equal(t, tt.want, stderr)
		})
	}

	t.Run("a resource and itself", func(t *testing.T) {
		assert.Equal(t, "TARGET and SOURCE are the same resource, default/Ingress/shop\n",
			assertWhy(t, whyShop, "Ingress/shop", "default/Ingress/shop"))
	})

	t.Run("a generateName object by its ID", func(t *testing.T) {
		got := assertWhy(t, whyJobs, "Secret/first", "default/Job/mig-*")

		assert.Equal(t, []string{"Job/mig-*", "Secret/first"}, treeNames(got))
	})

	t.Run("a generateName object by the name that the tree gives it", func(t *testing.T) {
		got := assertWhy(t, whyJobs, "Secret/first", "Job/mig-*")

		assert.Equal(t, []string{"Job/mig-*", "Secret/first"}, treeNames(got))
	})

	t.Run("a generateName object as TARGET", func(t *testing.T) {
		code, _, stderr := run(t, whyJobs, "why", "Job/mig-*", "Secret/first")

		assert.Equal(t, exitFound, code, stderr)
		assert.Equal(t, "no path from default/Secret/first to default/Job/mig-*\n", stderr)
	})

	t.Run("across namespaces", func(t *testing.T) {
		got := assertWhy(t, whyTwoNamespaces, "ServiceAccount/app", "ops/RoleBinding/ops-read")

		assert.Equal(t, []string{"ops/RoleBinding/ops-read", "shop/ServiceAccount/app"}, treeNames(got))
	})

	// The path is in one namespace, but the input is not.
	t.Run("names are those of the whole input", func(t *testing.T) {
		got := assertWhy(t, whyTwoNamespaces, "ServiceAccount/app", "Deployment/web")

		assert.Equal(t, []string{"shop/Deployment/web", "shop/ServiceAccount/app"}, treeNames(got))
	})

	t.Run("in a cycle", func(t *testing.T) {
		got := assertWhy(t, whyCycle, "Service/db", "StatefulSet/db")

		assert.Equal(t, []string{"StatefulSet/db", "Service/db"}, treeNames(got))
		assert.NotContains(t, got, "(*)")
	})
}

func TestWhyCommand_Matches(t *testing.T) {
	const two = "Secret/* matches 2 resources; give one of:\n\tdefault/Secret/db-creds\n\tdefault/Secret/unused\n"

	tests := []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{name: "no TARGET", args: []string{"Secret/absent"}, want: "Secret/absent: no resource matches\n"},
		{name: "no TARGET of a path", args: []string{"Secret/absent", "Ingress/shop"}, want: "Secret/absent: no resource matches\n"},
		{name: "no SOURCE", args: []string{"Secret/unused", "Job/x"}, want: "Job/x: no resource matches\n"},
		{name: "two for SOURCE", args: []string{"Ingress/shop", "Secret/*"}, want: two},
		{name: "two for TARGET", args: []string{"Secret/*", "Ingress/shop"}, want: two},
		{name: "a kind alone", args: []string{"secret"}, want: "secret: no resource matches; for the kind, write 'secret/*'\n"},
		{name: "a kind alone as SOURCE", args: []string{"Ingress/shop", "Secret"}, want: "for the kind, write 'Secret/*'"},
		{name: "a name that is no kind", args: []string{"nothing"}, want: "nothing: no resource matches\n"},
		{name: "a name that is no kind in a namespace", args: []string{"default/nothing"}, want: "default/nothing: no resource matches\n"},
		{name: "a kind in a namespace", args: []string{"default/Secret"}, want: "default/Secret: no resource matches; for the kind, write 'default/Secret/*'\n"},
		{name: "a kind in another namespace", args: []string{"prod/Secret"}, want: "prod/Secret: no resource matches\n"},
		{name: "a kind in a namespace as SOURCE", args: []string{"Ingress/shop", "default/Deployment"}, want: "for the kind, write 'default/Deployment/*'"},
		{name: "an excluded TARGET", args: []string{"Secret/db-creds", "--exclude", "Secret"}, want: "Secret/db-creds: " + excludedMatch},
		{
			name: "a generateName glob that is no ID", stdin: whyJobs,
			args: []string{"Secret/first", "Job/*"},
			want: "Job/* matches 2 resources; give one of:\n\tdefault/Job/mig-*\n\tdefault/Job/mig-*(2)\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdin := tt.stdin
			if stdin == "" {
				stdin = whyShop
			}

			stderr := assertWhyError(t, stdin, tt.want, tt.args...)

			assert.NotContains(t, stderr, "--help", "not a usage error")
		})
	}
}

const (
	excludedMatch = "no resource matches; what it matches is excluded by --exclude, the config or the default " +
		"(--exclude '' excludes nothing)\n"
)

func TestWhyCommand_Excluded(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, config, "exclude:\n  kinds: [Secret]\n")

	tests := []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{name: "by default", stdin: ownedPod, args: []string{"Pod/web-1"}, want: "Pod/web-1: " + excludedMatch},
		{name: "by default, a glob", stdin: ownedPod, args: []string{"Pod/web-*"}, want: "Pod/web-*: " + excludedMatch},
		{name: "by the flag as SOURCE", stdin: whyShop, args: []string{"Secret/db-creds", "Ingress/shop", "--exclude", "Ingress"}, want: "Ingress/shop: " + excludedMatch},
		{name: "by the config", stdin: whyShop, args: []string{"Secret/db-creds", "--config", config}, want: "Secret/db-creds: " + excludedMatch},
		{name: "only referred to by what is excluded", stdin: ownedPod, args: []string{"Secret/gone"}, want: "Secret/gone: " + excludedMatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertWhyError(t, tt.stdin, tt.want, tt.args...)
		})
	}

	t.Run("a Pod that belongs to nothing is shown by default", func(t *testing.T) {
		const lonePod = "apiVersion: v1\nkind: Pod\nmetadata: {name: web-1}\n" +
			"spec:\n  containers: [{name: c, image: i, envFrom: [{secretRef: {name: gone}}]}]\n"

		assert.Equal(t, []string{"Secret/gone", "Pod/web-1"}, treeNames(assertWhy(t, lonePod, "Secret/gone")))
	})

	t.Run("excluding nothing shows it", func(t *testing.T) {
		assert.Contains(t, assertWhy(t, ownedPod, "Secret/gone", "--exclude", ""), "Pod/web-1")
	})

	const (
		hidden   = "only excluded resources depend on default/Secret/gone; --exclude '' shows them\n"
		declared = "\n---\napiVersion: v1\nkind: Secret\nmetadata: {name: gone}\n"
		unused   = "---\napiVersion: v1\nkind: Secret\nmetadata: {name: spare}\n"
	)

	t.Run("what depends on TARGET", func(t *testing.T) {
		assert.Equal(t, hidden, assertWhy(t, ownedPod+declared, "Secret/gone"))
		assert.Equal(t, hidden, assertWhy(t, ownedPod+declared, "Secret/gone", "-q"))
	})

	t.Run("what depends on one of two", func(t *testing.T) {
		assert.Equal(t, hidden+"nothing in the input depends on default/Secret/spare\n",
			assertWhy(t, ownedPod+declared+unused, "Secret/*"))
	})

	t.Run("beside one that has a tree", func(t *testing.T) {
		got := assertWhy(t, whyShop+"---"+ownedPod+declared, "Secret/*")

		assert.Contains(t, treeNames(got), "Deployment/api")
		assert.True(t, strings.HasSuffix(got, "\n"+hidden), got)
		assert.NotContains(t, got, "nothing in the input", "the tree shows that default/Secret/unused is alone")
	})

	t.Run("a name that nothing has", func(t *testing.T) {
		stderr := assertWhyError(t, ownedPod, "Pod/web-2: no resource matches\n", "Pod/web-2")

		assert.NotContains(t, stderr, "excluded")
	})
}

func TestWhyCommand_Sources(t *testing.T) {
	file := writeTestInput(t, whyShop)
	dir := writeDir(t, map[string]string{"shop.yaml": whyShop})
	want := []string{"Service/api", "Ingress/shop"}

	tests := []struct {
		name  string
		stdin string
		args  []string
	}{
		{name: "stdin without --file", stdin: whyShop},
		{name: "stdin as -", stdin: whyShop, args: []string{"-f", "-"}},
		{name: "a file", args: []string{"-f", file}},
		{name: "a directory", args: []string{"--file", dir}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := assertWhy(t, tt.stdin, append([]string{"Service/api"}, tt.args...)...)

			assert.Equal(t, want, treeNames(got))
		})
	}

	t.Run("a terminal is not read", func(t *testing.T) {
		code, stdout, stderr := runWith(t, terminal{unread{t}}, "why", "Secret/x")

		assert.Equal(t, exitError, code)
		assert.Empty(t, stdout)
		assert.Equal(t, "Error: "+noInputForWhy+"\nRun 'cartographer why --help' for usage.\n", stderr)
	})

	t.Run("a terminal is read with -", func(t *testing.T) {
		code, _, stderr := runWith(t, terminal{strings.NewReader(whyShop)}, "why", "Service/api", "-f", "-")

		assert.Equal(t, exitOK, code, stderr)
	})

	t.Run("a file that is absent", func(t *testing.T) {
		assertWhyError(t, "", "failed to read input file", "x", "-f", filepath.Join(dir, "absent"))
	})

	t.Run("empty stdin", func(t *testing.T) {
		assertWhyError(t, "", "stdin was empty", "x")
	})

	t.Run("no objects", func(t *testing.T) {
		assertWhyError(t, "---\n", "no Kubernetes objects in stdin", "x")
	})

	t.Run("notices unless quiet", func(t *testing.T) {
		dir := writeDir(t, map[string]string{"shop.yaml": whyShop, "kustomization.yaml": "resources: []\n"})

		code, _, stderr := run(t, "", "why", "Service/api", "-f", dir)
		assert.Equal(t, exitOK, code)
		assert.Contains(t, stderr, "warning: "+filepath.Join(dir, "kustomization.yaml"))

		assertWhy(t, "", "Service/api", "-f", dir, "-q")
	})
}

func TestWhyCommand_Cluster(t *testing.T) {
	items := map[string]string{
		"secrets": `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"creds","namespace":"prod"}}`,
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"api","namespace":"prod"},` +
			`"spec":{"template":{"spec":{"containers":[{"name":"c","envFrom":[{"secretRef":{"name":"creds"}}]}]}}}}`,
	}

	t.Run("reads it", func(t *testing.T) {
		isolate(t)
		asked := serveObjects(t, items)

		code, stdout, stderr := call("", "why", "Secret/creds", "--cluster", "-n", "prod")

		require.Equal(t, exitOK, code, stderr)
		assert.Equal(t, []string{"Secret/creds", "Deployment/api"}, treeNames(stdout))
		assert.NotEmpty(t, asked())
	})

	t.Run("and not stdin", func(t *testing.T) {
		isolate(t)
		serveObjects(t, items)

		var stdout strings.Builder
		code := Main([]string{"why", "Secret/creds", "--cluster", "-A"}, unread{t}, &stdout, io.Discard)

		assert.Equal(t, exitOK, code)
		assert.Contains(t, stdout.String(), "Deployment/api")
	})

	t.Run("at a terminal", func(t *testing.T) {
		isolate(t)
		serveObjects(t, items)

		code := Main([]string{"why", "Secret/creds", "--cluster", "-A"}, terminal{unread{t}}, io.Discard, io.Discard)

		assert.Equal(t, exitOK, code)
	})

	t.Run("that fails", func(t *testing.T) {
		isolate(t)
		useCluster(t, urlUser, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })

		code, stdout, _ := call("", "why", "x", "--cluster")

		assert.Equal(t, exitError, code)
		assert.Empty(t, stdout)
	})
}

// A wrong command line is reported before anything is read.
func TestWhyCommand_UsageErrors(t *testing.T) {
	const usage = "Run 'cartographer why --help' for usage."

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "no argument", want: "accepts between 1 and 2 arg(s), received 0"},
		{name: "three arguments", args: []string{"a", "b", "c"}, want: "received 3"},
		{name: "unknown flag", args: []string{"a", "--bogus"}, want: "unknown flag: --bogus"},
		{name: "cluster with --file", args: []string{"a", "--cluster", "-f", "x.yaml"}, want: "--cluster and --file are mutually exclusive"},
		{name: "cluster with an empty --file", args: []string{"a", "--cluster", "-f", ""}, want: "--cluster and --file are mutually exclusive"},
		{name: "empty --file", args: []string{"a", "-f", ""}, want: "--file is empty"},
		{name: "all namespaces without cluster", args: []string{"a", "-A"}, want: "--all-namespaces can only"},
		{name: "context without cluster", args: []string{"a", "--context", "x"}, want: "--context can only"},
		{name: "exclude", args: []string{"a", "--exclude", "Sec*"}, want: "--exclude: invalid kind"},
		{name: "empty TARGET", args: []string{""}, want: "empty part"},
		{name: "bad TARGET", args: []string{"Secret/["}, want: "invalid pattern"},
		{name: "bad SOURCE", args: []string{"a", "a/b/c/d"}, want: "more than three parts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runWith(t, unread{t}, append([]string{"why"}, tt.args...)...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, tt.want)
			assert.Contains(t, stderr, usage)
			assert.NotContains(t, stderr, "PATH")
		})
	}
}

func TestWhyCommand_Help(t *testing.T) {
	out := assertWhy(t, "", "--help")

	assert.Contains(t, out, "why TARGET [SOURCE]")
	assert.Contains(t, out, "--file")
	assert.Contains(t, out, "Examples:")
	assert.Contains(t, out, "The exit code is 0 on an answer, 1 when no path leads from SOURCE to TARGET,\nand 2 on an error")
	assert.Contains(t, out, "Excluded resources, by default Pods and ReplicaSets that belong to another\nobject, are not shown.\n")
}

func TestWhyCommand_ControlCharacters(t *testing.T) {
	const hostile = `
apiVersion: v1
kind: Secret
metadata: {name: "s\e[31m"}
---
apiVersion: v1
kind: Secret
metadata: {name: "t\u009b2J\nerror: forged"}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: "c\e]0;x\a"}
---
apiVersion: v1
kind: Pod
metadata: {name: "p\rq"}
spec:
  containers: [{name: c, image: i:1, envFrom: [{secretRef: {name: "s\e[31m"}}]}]
`
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{name: "tree", args: []string{"Secret/s*"}, want: `Secret/s\x1b[31m`},
		{name: "nothing depends", args: []string{"ConfigMap/*"}, want: `default/ConfigMap/c\x1b]0;x\a`},
		{name: "path", args: []string{"Secret/s*", "Pod/*"}, want: `Pod/p\rq`},
		{name: "no path", args: []string{"Secret/t*", "Pod/*"}, code: exitFound, want: `default/Secret/t\u009b2J\nerror: forged`},
		{name: "same resource", args: []string{"Pod/*", "Pod/*"}, want: `default/Pod/p\rq`},
		{name: "matches", args: []string{"Secret/*", "Pod/*"}, code: exitError, want: "\n\tdefault/Secret/s\\x1b[31m\n\tdefault/Secret/t\\u009b2J\\nerror: forged\n"},
		{name: "no match", args: []string{"a\x1b2J"}, code: exitError, want: `a\x1b2J: no resource matches`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, hostile, append([]string{"why"}, tt.args...)...)

			assert.Equal(t, tt.code, code, stderr)
			assert.Contains(t, stdout+stderr, tt.want)
			for _, raw := range []string{"\x1b", "\u009b", "\r", "\a", "\nerror: forged"} {
				assert.NotContains(t, stdout+stderr, raw)
			}
		})
	}
}
