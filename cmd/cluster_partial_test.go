package cmd

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/klog/v2"
)

const (
	partialError = "Error: failed to read the cluster in full, so nothing is written:\n"
	excludeHint  = "To run without a kind, name it in --exclude or in the config's exclude.kinds, as in --exclude "

	secretsFailed = partialError + "\tsecrets: 500: the backend is down\n" + excludeHint + "Secret\n"
)

// answerFor gives the resource that code, and every other one a list.
func answerFor(resource string, code int) func(string) int {
	return func(asked string) int {
		if asked == resource {
			return code
		}
		return http.StatusOK
	}
}

// clusterCommands are the commands that read a cluster, with every format.
func clusterCommands() [][]string {
	var commands [][]string
	for _, format := range drawnFormats {
		command := []string{"analyze", "-o", format}
		if isImage(format) {
			command = append(command, "--out", "-") // or it is refused before the read
		}
		commands = append(commands, command)
	}
	for _, format := range reportFormats {
		commands = append(commands, []string{"check", "-o", format})
	}
	return append(commands, []string{"why", "ConfigMap/held"})
}

func TestCluster_PartialReadWritesNothing(t *testing.T) {
	for _, command := range clusterCommands() {
		name := strings.Join(command, " ")
		args := append(command, "--cluster")

		t.Run(name, func(t *testing.T) {
			isolate(t)
			serveCluster(t, answerFor("secrets", http.StatusInternalServerError))

			code, stdout, stderr := call("", args...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Equal(t, secretsFailed, stderr)
		})

		if command[0] == "why" {
			continue // it has no --out
		}
		t.Run(name+" to a file", func(t *testing.T) {
			isolate(t)
			serveCluster(t, answerFor("secrets", http.StatusInternalServerError))
			dir := t.TempDir()
			kept, missing := filepath.Join(dir, "kept"), filepath.Join(dir, "missing")
			writeFile(t, kept, "from an earlier run")

			for _, out := range []string{kept, missing} {
				code, stdout, stderr := call("", append(args, "--out", out)...)

				assert.Equal(t, 2, code)
				assert.Empty(t, stdout)
				assert.Equal(t, secretsFailed, stderr)
			}

			data, err := os.ReadFile(kept)
			require.NoError(t, err)
			assert.Equal(t, "from an earlier run", string(data))
			assert.NoFileExists(t, missing)
		})
	}
}

// diff reads no cluster, so it has no half of one to present.
func TestDiffCommand_ReadsNoCluster(t *testing.T) {
	var requests atomic.Int32
	useCluster(t, urlUser, func(http.ResponseWriter, *http.Request) { requests.Add(1) })
	manifest := writeTestInput(t, loneConfigMapYAML)
	out := filepath.Join(t.TempDir(), "changes.txt")

	code, stdout, stderr := runMain(strings.NewReader(""),
		[]string{"diff", manifest, manifest, "--cluster", "--out", out})

	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "unknown flag: --cluster")
	assert.NoFileExists(t, out)
	assert.Zero(t, requests.Load())
}

func TestCluster_RefusedKindIsWarnedAndTheRestWritten(t *testing.T) {
	for _, command := range [][]string{{"analyze", "-o", "json"}, {"check"}, {"why", "ConfigMap/held"}} {
		t.Run(command[0], func(t *testing.T) {
			isolate(t)
			serveCluster(t, answerFor("secrets", http.StatusForbidden))

			code, stdout, stderr := call("", append(command, "--cluster")...)

			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stderr, "warning: secrets: forbidden\n")
			assert.NotContains(t, stderr, "Error:")
			switch command[0] {
			case "why":
				assert.Contains(t, stdout, "held")
			case "analyze":
				assert.NotEmpty(t, stdout)
			}
		})
	}
}

func TestCluster_ExcludedKindMayFail(t *testing.T) {
	const hpas = "horizontalpodautoscalers"
	tests := []struct {
		name     string
		resource string
		args     []string
		config   string
		warning  string // empty when the run fails
	}{
		{name: "by kind", resource: "secrets", args: []string{"--exclude", "Secret"}, warning: "secrets"},
		{name: "in any case", resource: "secrets", args: []string{"--exclude", "secret"}, warning: "secrets"},
		{
			name: "by kind and group", resource: hpas,
			args:    []string{"--exclude", "Pod,HorizontalPodAutoscaler.autoscaling"},
			warning: hpas + ".autoscaling",
		},
		{name: "by the config", resource: "secrets", config: "exclude:\n  kinds: [Secret]\n", warning: "secrets"},
		{name: "another kind", resource: "secrets", args: []string{"--exclude", "ConfigMap"}},
		{name: "the kind of another group", resource: "secrets", args: []string{"--exclude", "Secret.apps"}},
		// A pattern is for names, and may leave some of the kind in.
		{name: "a pattern", resource: "secrets", args: []string{"--exclude", "Secret/*"}},
		{name: "nothing", resource: "secrets", args: []string{"--exclude", ""}},
		{
			name: "--exclude in place of the config", resource: "secrets",
			config: "exclude:\n  kinds: [Secret]\n", args: []string{"--exclude", "ConfigMap"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := isolate(t)
			writeFile(t, filepath.Join(s.work, configName), tc.config)
			serveCluster(t, answerFor(tc.resource, http.StatusInternalServerError))

			code, stdout, stderr := call("", append([]string{"analyze", "--cluster", "-o", "json"}, tc.args...)...)

			if tc.warning == "" {
				assert.Equal(t, 2, code)
				assert.Empty(t, stdout)
				assert.True(t, strings.HasPrefix(stderr, partialError), stderr)
				return
			}
			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stderr, "warning: "+tc.warning+": 500: the backend is down\n")
			assert.NotContains(t, stderr, "Error:")
			assert.NotEmpty(t, stdout)
		})
	}

	for _, command := range [][]string{{"check"}, {"why", "ConfigMap/held"}} {
		t.Run(command[0], func(t *testing.T) {
			isolate(t)
			serveCluster(t, answerFor("secrets", http.StatusInternalServerError))

			code, _, stderr := call("", append(command, "--cluster", "--exclude", "Secret")...)

			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stderr, "warning: secrets: 500: the backend is down\n")
		})
	}
}

// Each kind that failed is named with its cause, and only an error is printed
// with --quiet.
func TestCluster_EveryFailedKindIsNamed(t *testing.T) {
	failures := func(resource string) int {
		switch resource {
		case "pods":
			return http.StatusForbidden
		case "secrets":
			return http.StatusInternalServerError
		case "services":
			return 0
		case "horizontalpodautoscalers":
			return http.StatusServiceUnavailable
		default:
			return http.StatusOK
		}
	}
	const named = excludeHint + "Service,Secret,HorizontalPodAutoscaler.autoscaling\n"

	for name, flags := range map[string][]string{"by default": nil, "quiet": {"-q"}} {
		t.Run(name, func(t *testing.T) {
			isolate(t)
			serveCluster(t, failures)

			code, stdout, stderr := call("", append([]string{"check", "--cluster"}, flags...)...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			if name == "quiet" {
				assert.True(t, strings.HasPrefix(stderr, partialError), stderr)
			} else {
				assert.True(t, strings.HasPrefix(stderr, "warning: pods: forbidden\n"+partialError), stderr)
			}
			assert.Regexp(t, `\n\tservices: unreachable: .*malformed HTTP.*\n\tsecrets: 500: the backend is down\n`+
				`\thorizontalpodautoscalers\.autoscaling: 503: the backend is down\n`, stderr)
			assert.True(t, strings.HasSuffix(stderr, named), stderr)
			assert.NotContains(t, stderr, urlUser)
			assert.NotContains(t, stderr, "alice")
		})
	}
}

func TestCluster_UnreadCustomKinds(t *testing.T) {
	const (
		kinds = "Rollout, Certificate.pki.example.com, ClusterIssuer.pki.example.com, Issuer.pki.example.com"
		all   = "Rollout,Certificate.pki.example.com,ClusterIssuer.pki.example.com,Issuer.pki.example.com"
		stale = `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"pki.example.com"},` +
			`"versions":[{"version":"v1","freshness":"Stale"}]},{"metadata":{"name":"argoproj.io"},` +
			`"versions":[{"version":"v1alpha1","resources":[{"resource":"rollouts",` +
			`"responseKind":{"kind":"Rollout"},"scope":"Namespaced","verbs":["list"]}]}]}]}`
		staleKinds = "Certificate.pki.example.com, ClusterIssuer.pki.example.com, Issuer.pki.example.com"
	)
	unavailable := answer(http.StatusServiceUnavailable,
		`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"down","code":503}`)
	tests := []struct {
		name    string
		apis    http.HandlerFunc
		line    string // what is said of discovery
		exclude string
		fails   bool
	}{
		{
			name: "discovery fails", apis: unavailable, fails: true, exclude: all,
			line: "discovery: 503: down, so --cluster did not read " + kinds,
		},
		{
			name: "discovery without items", apis: answer(http.StatusOK, `{"kind":"APIGroupDiscoveryList"}`),
			fails: true, exclude: all,
			line: "discovery: unreadable: the answer cannot be decoded, so --cluster did not read " + kinds,
		},
		{
			name: "a stale group", apis: answer(http.StatusOK, stale), fails: true,
			exclude: "Certificate.pki.example.com,ClusterIssuer.pki.example.com,Issuer.pki.example.com",
			line: "discovery: stale: the server has no current discovery of pki.example.com/v1, " +
				"so --cluster did not read " + staleKinds,
		},
		{
			name: "discovery refused", apis: forbidden(), exclude: all,
			line: "discovery: forbidden, so --cluster did not read " + kinds,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			serveCustom(t, map[string]string{"secrets": checkoutSecret}, map[string]http.HandlerFunc{"/apis": tc.apis})
			args := append([]string{"analyze", "--cluster", "-A", "-o", "json"}, refsArgs(t)...)

			code, stdout, stderr := call("", args...)

			if !tc.fails {
				require.Equal(t, 0, code, stderr)
				assert.Contains(t, stderr, "warning: "+tc.line+"\n")
				assert.NotEmpty(t, stdout)
				return
			}
			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, partialError+"\t"+tc.line+"\n"+excludeHint+tc.exclude+"\n")

			code, stdout, stderr = call("", append(args, "--exclude", tc.exclude)...)

			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stderr, "warning: "+tc.line+"\n")
			assert.NotEmpty(t, stdout)
		})
	}

	t.Run("excluding some of them is not enough", func(t *testing.T) {
		isolate(t)
		serveCustom(t, map[string]string{"secrets": checkoutSecret},
			map[string]http.HandlerFunc{"/apis": unavailable})
		args := append([]string{"analyze", "--cluster", "-A"}, refsArgs(t)...)

		code, stdout, stderr := call("", append(args, "--exclude", "Rollout,Certificate")...)

		assert.Equal(t, 2, code)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, excludeHint+"ClusterIssuer.pki.example.com,Issuer.pki.example.com\n")
	})
}

// A kind without a group may be in any group, so a stale one matters to it.
func TestCluster_UngroupedKindAndStaleDiscovery(t *testing.T) {
	const (
		rollouts = `{"metadata":{"name":"argoproj.io"},"versions":[{"version":"v1alpha1","resources":[` +
			`{"resource":"rollouts","responseKind":{"kind":"Rollout"},"scope":"Namespaced","verbs":["list"]}]}]}`
		metrics = `{"metadata":{"name":"metrics.k8s.io"},"versions":[{"version":"v1beta1","freshness":"Stale"}]}`
		staleBy = "discovery: stale: the server has no current discovery of metrics.k8s.io/v1beta1"
		hint    = "Or give Rollout its group in the --refs file, so that no other group is looked at for it\n"
	)
	groups := func(items ...string) http.HandlerFunc {
		return answer(http.StatusOK,
			`{"kind":"APIGroupDiscoveryList","items":[`+strings.Join(items, ",")+`]}`)
	}
	run := func(t *testing.T, apis http.HandlerFunc, refs string, flags ...string) (int, string, string) {
		t.Helper()
		isolate(t)
		serveCustom(t, map[string]string{"secrets": checkoutSecret}, map[string]http.HandlerFunc{"/apis": apis})
		args := []string{"analyze", "--cluster", "-A", "-o", "json", "--refs", writeRefs(t, refs)}
		return call("", append(args, flags...)...)
	}
	const unsearched = "warning: " + staleBy + ", which was not searched for Rollout\n"

	t.Run("found in one group while another is stale", func(t *testing.T) {
		code, stdout, stderr := run(t, groups(rollouts, metrics), argoRefs)

		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stderr, unsearched)
		assert.NotContains(t, stderr, "Error:")
		assert.NotEmpty(t, stdout)
	})

	t.Run("found and quiet", func(t *testing.T) {
		code, _, stderr := run(t, groups(rollouts, metrics), argoRefs, "-q")

		assert.Equal(t, 0, code)
		assert.Empty(t, stderr)
	})

	t.Run("found while no group is stale", func(t *testing.T) {
		code, _, stderr := run(t, groups(rollouts), argoRefs)

		require.Equal(t, 0, code, stderr)
		assert.NotContains(t, stderr, "discovery")
	})

	t.Run("absent with a stale group", func(t *testing.T) {
		code, stdout, stderr := run(t, groups(metrics), argoRefs)

		assert.Equal(t, 2, code)
		assert.Empty(t, stdout)
		assert.True(t, strings.HasSuffix(stderr, partialError+"\t"+staleBy+
			", so --cluster did not read Rollout\n"+excludeHint+"Rollout\n"+hint), stderr)
		assert.NotContains(t, stderr, "not searched")
	})

	t.Run("a kind with a group has no such way out", func(t *testing.T) {
		grouped := strings.ReplaceAll(argoRefs, "kind: Rollout,", "kind: Rollout, group: metrics.k8s.io,")

		code, _, stderr := run(t, groups(metrics), grouped)

		assert.Equal(t, 2, code)
		assert.True(t, strings.HasSuffix(stderr, excludeHint+"Rollout.metrics.k8s.io\n"), stderr)
	})

	t.Run("a failed discovery is not resolved by a group", func(t *testing.T) {
		code, _, stderr := run(t, answer(http.StatusServiceUnavailable, ""), argoRefs)

		assert.Equal(t, 2, code)
		assert.True(t, strings.HasSuffix(stderr, excludeHint+"Rollout\n"), stderr)
	})

	// The name of a resource is the server's to choose.
	t.Run("a name cannot split the error", func(t *testing.T) {
		forged := strings.Replace(rollouts, `"resource":"rollouts"`, `"resource":"rollouts\nforged"`, 1)
		isolate(t)
		serveCustom(t, nil, map[string]http.HandlerFunc{
			"/apis": groups(forged),
			"/apis/argoproj.io/v1alpha1/rollouts\nforged": answer(http.StatusInternalServerError,
				`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"down","code":500}`),
		})

		code, _, stderr := call("", "analyze", "--cluster", "-A", "--refs", writeRefs(t, argoRefs))

		assert.Equal(t, 2, code)
		assert.Contains(t, stderr, partialError+"\trollouts\\nforged.argoproj.io: 500: down\n")
	})
}

// allocation are a Deployment and a claim that use what dynamic resource
// allocation and the attributes of a volume name, by resource.
func allocation() map[string]string {
	return map[string]string{
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"train","namespace":"default"},` +
			`"spec":{"template":{"spec":{"resourceClaims":[{"name":"a","resourceClaimName":"shared"},` +
			`{"name":"b","resourceClaimTemplateName":"gpu"}]}}}}`,
		"persistentvolumeclaims": `{"apiVersion":"v1","kind":"PersistentVolumeClaim",` +
			`"metadata":{"name":"data","namespace":"default"},"spec":{"volumeAttributesClassName":"gold"}}`,
		"resourceclaims": `{"apiVersion":"resource.k8s.io/v1","kind":"ResourceClaim",` +
			`"metadata":{"name":"shared","namespace":"default"}}`,
		"resourceclaimtemplates": `{"apiVersion":"resource.k8s.io/v1","kind":"ResourceClaimTemplate",` +
			`"metadata":{"name":"gpu","namespace":"default"}}`,
		"volumeattributesclasses": `{"apiVersion":"storage.k8s.io/v1","kind":"VolumeAttributesClass",` +
			`"metadata":{"name":"gold"}}`,
	}
}

func TestAnalyzeCommand_Cluster_AllocationKinds(t *testing.T) {
	drawn := []string{"shared", "gpu", "gold"}
	for _, format := range drawnFormats {
		t.Run(format, func(t *testing.T) {
			needGraphviz(t, format)
			isolate(t)
			serveObjects(t, allocation())
			args := []string{"--cluster", "-A"}

			var output []byte
			if isImage(format) {
				output = analyzeToFile(t, format, args...)
				assertOpening(t, format, output)
			} else {
				code, stdout, stderr := call("", append([]string{"analyze", "-o", format}, args...)...)
				require.Equal(t, 0, code, stderr)
				output = []byte(stdout)
			}

			switch format {
			case graphPNG: // it has no text to read
			case graphJSON:
				declared, _ := decodeGraph(t, output)
				for _, id := range []string{
					"default/ResourceClaim/shared", "default/ResourceClaimTemplate/gpu", "VolumeAttributesClass/gold",
				} {
					assert.True(t, declared[id], "%s in %v", id, declared)
				}
			default:
				for _, name := range drawn {
					assert.Contains(t, string(output), name)
				}
			}
		})
	}
}

func TestCheckCommand_Cluster_AllocationKinds(t *testing.T) {
	held := allocation()
	// without has the objects that refer and none of those referred to.
	without := map[string]string{
		"deployments":            held["deployments"],
		"persistentvolumeclaims": held["persistentvolumeclaims"],
	}
	missing := []string{"ResourceClaim/shared", "ResourceClaimTemplate/gpu", "VolumeAttributesClass/gold"}

	t.Run("missing objects are found", func(t *testing.T) {
		isolate(t)
		serveObjects(t, without)

		code, stdout, stderr := call("", "check", "--cluster", "-A")

		require.Equal(t, 1, code, stderr)
		for _, name := range missing {
			assert.Contains(t, stdout, name)
		}
		assert.Contains(t, stdout, "3 broken references")
	})

	t.Run("objects that are there are not", func(t *testing.T) {
		isolate(t)
		serveObjects(t, held)

		code, stdout, stderr := call("", "check", "--cluster", "-A")

		require.Equal(t, 0, code, stdout+stderr)
		assert.NotContains(t, stdout, "skipped")
	})

	t.Run("a server without the kinds cannot say", func(t *testing.T) {
		isolate(t)
		useCluster(t, urlUser, func(w http.ResponseWriter, r *http.Request) {
			resource := path.Base(r.URL.Path)
			switch resource {
			case "resourceclaims", "resourceclaimtemplates", "volumeattributesclasses":
				http.NotFound(w, r)
				return
			case "api", "apis":
				answer(http.StatusOK, noDiscovery)(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"List","items":[`+without[resource]+`]}`)
		})

		code, stdout, stderr := call("", "check", "--cluster", "-A")

		require.Equal(t, 0, code, stdout+stderr)
		assert.Contains(t, stdout, "3 skipped (3 unread)")
		assert.Empty(t, stderr)
	})
}

// cutSecrets announces a longer list of Secrets than it sends.
func cutSecrets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if path.Base(r.URL.Path) == "secrets" {
		w.Header().Set("Content-Length", "4096")
		_, _ = io.WriteString(w, `{"apiVersion":"v1",`)
		return
	}
	_, _ = io.WriteString(w, heldList)
}

func TestCluster_CutBodyPrintsNoRawKlogLine(t *testing.T) {
	const logged = `level=WARN msg="Unexpected error when reading response body" err="unexpected EOF"`
	for _, tc := range []struct {
		name  string
		flags []string
		logs  bool
	}{
		{name: "by default", logs: true},
		{name: "verbose", flags: []string{"-v"}, logs: true},
		{name: "quiet", flags: []string{"-q"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			useCluster(t, urlUser, cutSecrets)
			processErr := processStderr(t)

			code, stdout, stderr := call("", append([]string{"analyze", "--cluster"}, tc.flags...)...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Empty(t, processErr(), "nothing goes to stderr by a way of its own")
			assert.Contains(t, stderr, "\tsecrets: ")
			if tc.logs {
				assert.Contains(t, stderr, logged)
			} else {
				assert.True(t, strings.HasPrefix(stderr, partialError), stderr)
				assert.NotContains(t, stderr, "level=")
			}
		})
	}
}

func TestBorrowLogger_Klog(t *testing.T) {
	const (
		failure = `level=WARN msg="a failure\x7f"`
		warning = `level=DEBUG msg="a warning"`
		direct  = `level=DEBUG msg="a direct line" key=value`
	)
	tests := []struct {
		name  string
		level slog.Level
		want  []string
	}{
		{name: "by default", level: slog.LevelWarn, want: []string{failure}},
		{name: "quiet", level: slog.LevelError},
		{name: "verbose", level: slog.LevelDebug, want: []string{failure, warning, direct}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			processErr := processStderr(t)
			var (
				logged strings.Builder
				level  slog.LevelVar
			)
			restore := borrowLogger(&logged, &level)
			level.Set(tc.level)

			klog.Error("a failure\x7f")
			klog.Warning("a warning")
			klog.FromContext(context.Background()).Info("a direct line", "key", "value")
			// client-go logs bodies and headers at these levels.
			klog.V(1).Info("a verbose line")
			klog.FromContext(context.Background()).V(8).Info("a body")
			restore()

			var want string
			for _, line := range tc.want {
				want += line + "\n"
			}
			assert.Equal(t, want, logged.String())
			assert.Empty(t, processErr())

			klog.Error("after the run")
			klog.Flush()
			assert.Contains(t, processErr(), "after the run", "klog is put back")
			assert.Equal(t, want, logged.String())
		})
	}
}

// A group with a stale version may hold what the server answers 404 for.
func TestCluster_NotFoundKindAndStaleDiscovery(t *testing.T) {
	const budgets = "/apis/policy/v1/poddisruptionbudgets"
	groups := func(group, version string) http.HandlerFunc {
		return answer(http.StatusOK, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"`+group+
			`"},"versions":[`+version+`]}]}`)
	}
	const (
		stale   = `{"version":"v1beta1","freshness":"Stale"}`
		current = `{"version":"v1beta1","freshness":"Current"}`
		failed  = "\tpoddisruptionbudgets.policy: 404: not here\n"
	)
	serve := func(t *testing.T, apis http.HandlerFunc) {
		t.Helper()
		isolate(t)
		serveCustom(t, map[string]string{"secrets": checkoutSecret}, map[string]http.HandlerFunc{
			"/api":  answer(http.StatusOK, noDiscovery),
			"/apis": apis,
			budgets: answer(http.StatusNotFound,
				`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"not here","code":404}`),
		})
	}

	for _, command := range clusterCommands() {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			serve(t, groups("policy", stale))

			code, stdout, stderr := call("", append(command, "--cluster", "-A")...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Equal(t, partialError+failed+excludeHint+"PodDisruptionBudget.policy\n", stderr)
		})
	}

	t.Run("an excluded kind may fail", func(t *testing.T) {
		serve(t, groups("policy", stale))

		code, _, stderr := call("", "analyze", "--cluster", "-A", "--exclude", "PodDisruptionBudget")

		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stderr, "warning: poddisruptionbudgets.policy: 404: not here\n")
	})

	for name, apis := range map[string]http.HandlerFunc{
		"a group without a stale version": groups("policy", current),
		"another group is stale":          groups("metrics.k8s.io", stale),
	} {
		for _, command := range []string{"analyze", "check"} {
			t.Run(command+" leaves the kind out of "+name, func(t *testing.T) {
				serve(t, apis)

				code, _, stderr := call("", command, "--cluster", "-A")

				require.Equal(t, 0, code, stderr)
				assert.NotContains(t, stderr, "poddisruptionbudgets")
			})
		}
	}
}
