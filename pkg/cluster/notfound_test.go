package cluster

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	podsPath        = "/api/v1/namespaces/default/pods"
	deploymentsPath = "/apis/apps/v1/namespaces/default/deployments"
	daemonSetsPath  = "/apis/apps/v1/namespaces/default/daemonsets"
	ingressesPath   = "/apis/networking.k8s.io/v1/namespaces/default/ingresses"
	hpaPath         = "/apis/autoscaling/v2/namespaces/default/horizontalpodautoscalers"
)

func notFound() http.HandlerFunc {
	return status(http.StatusNotFound, "NotFound")
}

// serving is a discovery document with one group that serves one kind.
func serving(group, version, resource, kind string) http.HandlerFunc {
	return writeRaw(`{"kind":"APIGroupDiscoveryList","apiVersion":"apidiscovery.k8s.io/v2","items":[
{"metadata":{"name":"` + group + `"},"versions":[{"version":"` + version + `","resources":[
{"resource":"` + resource + `","responseKind":{"kind":"` + kind + `"},"scope":"Namespaced","verbs":["list"]}]}]}]}`)
}

func skippedReasons(skipped []Skipped) []string {
	var found []string
	for _, s := range skipped {
		found = append(found, s.Kind.Kind+" "+s.Reason)
	}
	return found
}

func discoveryRequests(api *apiServer) []string {
	var found []string
	for _, p := range api.paths() {
		if p == "/api" || p == "/apis" {
			found = append(found, p)
		}
	}
	return found
}

func TestFetch_NotFound(t *testing.T) {
	asked := []string{"/api", "/apis"}
	gateway := []schema.GroupKind{kind(gatewayAPI, "Gateway")}

	tests := []struct {
		name    string
		kinds   []schema.GroupKind
		replies map[string]http.HandlerFunc
		// skipped is empty where the 404 is quiet.
		skipped []string
		// discovery holds the requests for it that the run makes.
		discovery []string
		// failed is set when the run reports that Options.Kinds were not read.
		failed bool
	}{
		{
			name:    "a kind of the core group",
			replies: map[string]http.HandlerFunc{podsPath: notFound()},
			skipped: []string{"Pod 404"},
		},
		{
			name:      "a kind that discovery lists",
			replies:   map[string]http.HandlerFunc{deploymentsPath: notFound()},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
		},
		{
			name: "a kind that discovery lists in another version only",
			replies: map[string]http.HandlerFunc{
				hpaPath: notFound(),
				"/apis": serving("autoscaling", "v3", "horizontalpodautoscalers", "HorizontalPodAutoscaler"),
			},
			skipped:   []string{"HorizontalPodAutoscaler 404"},
			discovery: asked,
		},
		{
			name:      "a group that discovery does not list",
			replies:   map[string]http.HandlerFunc{ingressesPath: notFound()},
			discovery: asked,
		},
		{
			name:      "a kind that its group does not list",
			replies:   map[string]http.HandlerFunc{daemonSetsPath: notFound()},
			discovery: asked,
		},
		{
			name: "a kind of that name in another group",
			replies: map[string]http.HandlerFunc{
				ingressesPath: notFound(),
				"/apis":       serving("example.com", "v1", "ingresses", "Ingress"),
			},
			discovery: asked,
		},
		{
			name: "discovery fails",
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(),
				"/apis":         status(http.StatusServiceUnavailable, "down"),
			},
			discovery: asked,
		},
		{
			name: "no aggregated discovery",
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(),
				"/api":          writeRaw(`{"kind":"APIVersions","versions":["v1"]}`),
			},
			discovery: []string{"/api"},
		},
		{
			name: "several 404s ask once",
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(), daemonSetsPath: notFound(), ingressesPath: notFound(),
			},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
		},
		{
			name:      "discovery was asked for Options.Kinds",
			kinds:     gateway,
			replies:   map[string]http.HandlerFunc{deploymentsPath: notFound(), ingressesPath: notFound()},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
		},
		{
			name:  "discovery for Options.Kinds failed",
			kinds: gateway,
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(),
				"/apis":         status(http.StatusServiceUnavailable, "down"),
			},
			discovery: asked,
			failed:    true,
		},
		{
			name:  "a kind that discovery found",
			kinds: gateway,
			replies: map[string]http.HandlerFunc{
				"/apis/gateway.networking.k8s.io/v1/namespaces/default/gateways": notFound(),
			},
			skipped:   []string{"Gateway 404"},
			discovery: asked,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, tc.replies)

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default", Kinds: tc.kinds})

			require.NoError(t, err)
			assert.Equal(t, tc.skipped, skippedReasons(result.Skipped))
			for _, s := range result.Skipped {
				require.Error(t, s.Err)
				assert.NotContains(t, result.Listed, s.Kind)
			}
			assert.Equal(t, tc.discovery, discoveryRequests(api))
			assert.Equal(t, tc.failed, result.Discovery != nil)
			assert.Contains(t, result.Listed, kind("", "Service"), "the rest is read")
		})
	}
}

// A 404 after an answered page is a failure whatever discovery says: the server
// has the type, and what the first page held would be lost.
func TestFetch_NotFoundAfterAPage(t *testing.T) {
	tests := []struct {
		name string
		path string
		// next answers the request for the second page.
		next http.HandlerFunc
		want string
	}{
		{name: "a core kind", path: podsPath, next: notFound(), want: "Pod 404"},
		{name: "a kind that discovery does not list", path: ingressesPath, next: notFound(), want: "Ingress 404"},
		{
			name: "the full list after an expired token", path: ingressesPath,
			next: status(http.StatusGone, "Expired"), want: "Ingress 404",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, map[string]http.HandlerFunc{
				tc.path: func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.URL.Query().Get("continue") != "":
						tc.next(w, r)
					case r.URL.Query().Get("limit") != "":
						writeList(w, "page-2", "first")
					default:
						notFound()(w, r)
					}
				},
			})

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

			require.NoError(t, err)
			assert.Equal(t, []string{tc.want}, skippedReasons(result.Skipped))
			assert.NotContains(t, orderedNames(result.Objects), "first", "a type read in part is left out")
			assert.Len(t, result.Listed, len(namespaceLists)-1)
			assert.Empty(t, discoveryRequests(api), "nothing has to be asked")
		})
	}
}

// Every path answers 404, as behind a server URL with a wrong path.
func TestFetch_EveryAnswerIsNotFound(t *testing.T) {
	replies := map[string]http.HandlerFunc{"/api": notFound(), "/apis": notFound()}
	for _, path := range namespaceLists {
		replies[path] = notFound()
	}
	_, conn := newAPIServer(t, replies)

	result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

	require.ErrorContains(t, err, "failed to list any resource type (6 failed): failed to list pods")
	assert.Zero(t, result)
}
