package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// heldList is a list of one object, because a cluster without any is an error.
const heldList = `{"apiVersion":"v1","kind":"List","items":[` +
	`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"held","namespace":"default"}}]}`

// serveCluster makes a loopback server the current cluster, with a username in
// its URL. status gives the code that each resource is answered with: 200 is a
// list of one object, and 0 is a connection that breaks.
func serveCluster(t *testing.T, status func(resource string) int) {
	t.Helper()
	useCluster(t, func(w http.ResponseWriter, r *http.Request) {
		code := status(path.Base(r.URL.Path))
		if code == 0 {
			breakConnection(t, w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if code == http.StatusOK {
			_, _ = io.WriteString(w, heldList)
			return
		}
		message := "the backend is down"
		if code == http.StatusForbidden {
			message = `User \"alice\" cannot list`
		}
		_, _ = fmt.Fprintf(w,
			`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"%s","code":%d}`, message, code)
	})
}

// useCluster makes a loopback server answering with handler the current
// cluster, with a username in its URL.
func useCluster(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	writeFile(t, kubeconfig, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: %q}}]
users: [{name: u, user: {}}]
contexts: [{name: x, context: {cluster: c, user: u}}]
current-context: x
`, strings.Replace(server.URL, "//", "//someone@", 1)))
	t.Setenv("KUBECONFIG", kubeconfig)
}

// breakConnection answers with bytes that are not HTTP, a transport failure
// that client-go does not retry.
func breakConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := w.(http.Hijacker).Hijack()
	if !assert.NoError(t, err) { //nolint:testifylint // require must not be called from a handler
		return
	}
	_, _ = conn.Write([]byte("garbage\r\n\r\n"))
	assert.NoError(t, conn.Close())
}

// serveObjects makes a cluster that holds the items given for each resource,
// and returns the resources that were asked for.
func serveObjects(t *testing.T, items map[string]string) (asked func() []string) {
	t.Helper()
	var (
		mu   sync.Mutex
		seen []string
	)
	useCluster(t, func(w http.ResponseWriter, r *http.Request) {
		resource := path.Base(r.URL.Path)
		mu.Lock()
		seen = append(seen, resource)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"List","items":[%s]}`, items[resource])
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

func TestAnalyzeCommand_Cluster_SkippedTypesAreWarned(t *testing.T) {
	refuse := func(resource string) int {
		switch resource {
		case "secrets":
			return http.StatusForbidden
		case "horizontalpodautoscalers":
			return http.StatusServiceUnavailable
		default:
			return http.StatusOK
		}
	}
	// The one object that the server holds has no links.
	const (
		noLinksWarning = "warning: no links found among 1 resource\n"
		warnings       = "warning: secrets: forbidden\n" +
			"warning: horizontalpodautoscalers.autoscaling: 503: the backend is down\n" + noLinksWarning
	)

	for name, args := range map[string][]string{"one namespace": {"-n", "prod"}, "all namespaces": {"-A"}} {
		t.Run(name, func(t *testing.T) {
			isolate(t)
			serveCluster(t, refuse)

			code, stderr := runAnalyzeCluster(args...)

			require.Equal(t, 0, code, stderr)
			assert.True(t, strings.HasPrefix(stderr, warnings), stderr)
			assert.Equal(t, 3, strings.Count(stderr, "warning: "), stderr)
			assert.NotContains(t, stderr, "alice")
		})
	}

	t.Run("quiet hides them", func(t *testing.T) {
		isolate(t)
		serveCluster(t, refuse)

		code, stderr := runAnalyzeCluster("-q")

		assert.Equal(t, 0, code)
		assert.Empty(t, stderr)
	})

	t.Run("nothing skipped, nothing warned", func(t *testing.T) {
		isolate(t)
		serveCluster(t, func(string) int { return http.StatusOK })

		code, stderr := runAnalyzeCluster("-A")

		require.Equal(t, 0, code, stderr)
		assert.Equal(t, noLinksWarning, stderr)
	})
}

func TestAnalyzeCommand_Cluster_ConnectionErrorIsWarnedWithoutTheUsername(t *testing.T) {
	isolate(t)
	serveCluster(t, func(resource string) int {
		if resource == "secrets" {
			return 0
		}
		return http.StatusOK
	})

	code, stderr := runAnalyzeCluster()

	require.Equal(t, 0, code, stderr)
	assert.Regexp(t, `(?m)^warning: secrets: unreachable: .*malformed HTTP`, stderr)
	assert.NotContains(t, stderr, "someone")
}

// The skips of a read that found nothing say why it did.
func TestAnalyzeCommand_Cluster_NoObjects(t *testing.T) {
	refuseSecrets := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if path.Base(r.URL.Path) == "secrets" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w,
				`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"no","code":403}`)
			return
		}
		_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"List","items":[]}`)
	}
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "one namespace", args: []string{"-n", "prod"}, want: "namespace prod"},
		{name: "all namespaces", args: []string{"-A"}, want: "the cluster"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			useCluster(t, refuseSecrets)

			code, stdout, stderr := call("", append([]string{"analyze", "--cluster"}, tc.args...)...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Equal(t,
				"warning: secrets: forbidden\nError: no Kubernetes objects in "+tc.want+"\n", stderr)
		})
	}
}

// What the cluster returns is what is drawn, and a PriorityClass is read only
// with all namespaces.
func TestAnalyzeCommand_Cluster_ObjectsReachTheGraph(t *testing.T) {
	items := map[string]string{
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment",` +
			`"metadata":{"name":"web","namespace":"default"},` +
			`"spec":{"template":{"spec":{"priorityClassName":"high"}}}}`,
		"priorityclasses": `{"apiVersion":"scheduling.k8s.io/v1","kind":"PriorityClass",` +
			`"metadata":{"name":"high"},"value":1000}`,
	}

	for _, format := range allFormats {
		t.Run(format, func(t *testing.T) {
			image := format == "png" || format == "svg"
			if image && !graphvizAvailable() {
				t.Skip("graphviz not installed")
			}
			isolate(t)
			serveObjects(t, items)
			args := []string{"analyze", "--cluster", "-A", "-o", format}
			var file string
			if image {
				file = filepath.Join(t.TempDir(), "graph."+format)
				args = append(args, "--out", file)
			}

			code, stdout, stderr := call("", args...)

			require.Equal(t, 0, code, stderr)
			output := []byte(stdout)
			if image {
				var err error
				output, err = os.ReadFile(file)
				require.NoError(t, err)
			}
			assertOpening(t, format, output)
			switch format {
			case "png":
			case "json":
				assertNamed(t, output, resources{present: []string{"default/Deployment/web", "PriorityClass/high"}})
			default:
				assertNamed(t, output, resources{present: []string{"Deployment/web", "PriorityClass/high"}})
			}
		})
	}

	modes := []struct {
		name string
		args []string
		read bool
	}{
		{name: "declared with all namespaces", args: []string{"-A"}, read: true},
		{name: "not declared with one namespace", args: []string{"--namespace", "default"}},
	}
	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			asked := serveObjects(t, items)

			code, stdout, stderr := call("",
				append([]string{"analyze", "--cluster", "-o", "json"}, tc.args...)...)

			require.Equal(t, 0, code, stderr)
			var graph struct {
				Nodes []struct {
					ID       string `json:"id"`
					Declared bool   `json:"declared"`
				} `json:"nodes"`
			}
			require.NoError(t, json.Unmarshal([]byte(stdout), &graph))
			declared := make(map[string]bool, len(graph.Nodes))
			for _, node := range graph.Nodes {
				declared[node.ID] = node.Declared
			}
			assert.Equal(t, map[string]bool{"default/Deployment/web": true, "PriorityClass/high": tc.read}, declared)
			assert.Equal(t, tc.read, slices.Contains(asked(), "priorityclasses"), asked())
		})
	}
}

// The resource names in the warnings are derived from kinds, so each must come
// out as the one that was asked for.
func TestAnalyzeCommand_Cluster_WarningsNameEveryType(t *testing.T) {
	isolate(t)
	var (
		mu      sync.Mutex
		refused []string
	)
	serveCluster(t, func(resource string) int {
		if resource == "deployments" {
			return http.StatusOK
		}
		mu.Lock()
		defer mu.Unlock()
		refused = append(refused, resource)
		return http.StatusServiceUnavailable
	})

	code, stderr := runAnalyzeCluster("-A")

	require.Equal(t, 0, code, stderr)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, refused, 23)
	for _, resource := range refused {
		assert.Regexp(t, `(?m)^warning: `+resource+`(\.[a-z0-9.]+)?: 503: `, stderr)
	}
}
