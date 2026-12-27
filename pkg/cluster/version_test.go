package cluster

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// versionsOf writes the versions of a group, the preferred first, each serving
// one resource with these verbs.
func versionsOf(resource, kind, verbs string, versions ...string) string {
	written := make([]string, len(versions))
	for i, v := range versions {
		written[i] = `{"version":"` + v + `","resources":[{"resource":"` + resource +
			`","responseKind":{"kind":"` + kind + `"},"scope":"Namespaced","verbs":[` + verbs + `]}]}`
	}
	return strings.Join(written, ",")
}

func TestFetch_ServedVersion(t *testing.T) {
	const (
		claimsAt   = "/apis/resource.k8s.io/%/namespaces/default/resourceclaims"
		attributes = "/apis/storage.k8s.io/%/volumeattributesclasses"
		hpaAt      = "/apis/autoscaling/%/namespaces/default/horizontalpodautoscalers"
		list       = `"list"`
	)
	at := func(path, version string) string { return strings.Replace(path, "%", version, 1) }
	claim := kind(resourceAPI, "ResourceClaim")
	class := kind(storageAPI, "VolumeAttributesClass")
	hpa := kind("autoscaling", "HorizontalPodAutoscaler")
	claims := func(versions ...string) http.HandlerFunc {
		return apiGroups([2]string{resourceAPI, versionsOf("resourceclaims", "ResourceClaim", list, versions...)})
	}
	autoscalers := func(version string) http.HandlerFunc {
		return apiGroups([2]string{"autoscaling",
			versionsOf("horizontalpodautoscalers", "HorizontalPodAutoscaler", list, version)})
	}

	tests := []struct {
		name    string
		all     bool
		replies map[string]http.HandlerFunc
		// read is the path at the served version that must be read, and kind
		// what it lists. Without read, the kind is not listed.
		read    string
		kind    schema.GroupKind
		skipped []string
		// notAsked are paths that must not be requested.
		notAsked []string
	}{
		{
			name: "claims served only as beta are read at the preferred version",
			replies: map[string]http.HandlerFunc{
				at(claimsAt, "v1"): notFound(), "/apis": claims("v1beta2", "v1beta1"),
			},
			read: at(claimsAt, "v1beta2"), kind: claim,
			notAsked: []string{at(claimsAt, "v1beta1")},
		},
		{
			name: "a cluster-scoped kind served only as beta", all: true,
			replies: map[string]http.HandlerFunc{
				at(attributes, "v1"): notFound(),
				"/apis": apiGroups([2]string{storageAPI,
					versionsOf("volumeattributesclasses", "VolumeAttributesClass", list, "v1beta1")}),
			},
			read: at(attributes, "v1beta1"), kind: class,
		},
		{
			name:    "an older version of a stable kind",
			replies: map[string]http.HandlerFunc{at(hpaAt, "v2"): notFound(), "/apis": autoscalers("v1")},
			read:    at(hpaAt, "v1"), kind: hpa,
		},
		{
			name:    "a newer version than the table's",
			replies: map[string]http.HandlerFunc{at(hpaAt, "v2"): notFound(), "/apis": autoscalers("v3")},
			read:    at(hpaAt, "v3"), kind: hpa,
		},
		{
			name: "the asked version is stale and an older one is served",
			replies: map[string]http.HandlerFunc{
				at(claimsAt, "v1"): notFound(),
				"/apis": apiGroups([2]string{resourceAPI,
					staleV1 + "," + versionsOf("resourceclaims", "ResourceClaim", list, "v1beta1")}),
			},
			read: at(claimsAt, "v1beta1"), kind: claim,
		},
		{
			name: "the served version fails",
			replies: map[string]http.HandlerFunc{
				at(claimsAt, "v1"): notFound(), "/apis": claims("v1beta1"),
				at(claimsAt, "v1beta1"): status(http.StatusInternalServerError, "down"),
			},
			kind: claim, skipped: []string{"ResourceClaim 500"},
		},
		{
			name: "the served version is refused",
			replies: map[string]http.HandlerFunc{
				at(claimsAt, "v1"): notFound(), "/apis": claims("v1beta1"),
				at(claimsAt, "v1beta1"): status(http.StatusForbidden, "Refused"),
			},
			kind: claim, skipped: []string{"ResourceClaim forbidden"},
		},
		{
			name: "the served version is not found either",
			replies: map[string]http.HandlerFunc{
				at(claimsAt, "v1"): notFound(), "/apis": claims("v1beta1"),
				at(claimsAt, "v1beta1"): notFound(),
			},
			kind: claim, skipped: []string{"ResourceClaim 404"},
		},
		{
			name: "the asked version is served and fails",
			replies: map[string]http.HandlerFunc{
				at(claimsAt, "v1"): notFound(), "/apis": claims("v1beta2", "v1"),
			},
			kind: claim, skipped: []string{"ResourceClaim 404"},
			notAsked: []string{at(claimsAt, "v1beta2")},
		},
		{
			name: "another version that cannot be listed stays quiet",
			replies: map[string]http.HandlerFunc{
				at(claimsAt, "v1"): notFound(),
				"/apis": apiGroups([2]string{resourceAPI,
					versionsOf("resourceclaims", "ResourceClaim", `"get"`, "v1beta1")}),
			},
			kind: claim, notAsked: []string{at(claimsAt, "v1beta1")},
		},
		{
			name: "a kind that no version serves stays quiet",
			replies: map[string]http.HandlerFunc{
				at(claimsAt, "v1"): notFound(),
				"/apis": apiGroups([2]string{resourceAPI,
					versionsOf("deviceclasses", "DeviceClass", list, "v1beta1")}),
			},
			kind: claim, notAsked: []string{at(claimsAt, "v1beta1")},
		},
		{
			name: "a failed discovery leaves the 404 quiet",
			replies: map[string]http.HandlerFunc{
				at(claimsAt, "v1"): notFound(), "/apis": status(http.StatusServiceUnavailable, "down"),
			},
			kind: claim,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, tc.replies)
			opts := Options{Namespace: "default"}
			if tc.all {
				opts = Options{AllNamespaces: true}
			}

			result, err := Fetch(context.Background(), conn, opts)
			require.NoError(t, err)

			assert.Equal(t, tc.skipped, skippedReasons(result.Skipped))
			if tc.read == "" {
				assert.NotContains(t, result.Listed, tc.kind)
			} else {
				assert.Contains(t, result.Listed, tc.kind)
				assert.Contains(t, orderedNames(result.Objects), tc.read)
			}
			for _, path := range tc.notAsked {
				assert.NotContains(t, api.paths(), path)
			}
			assert.Equal(t, []string{"/api", "/apis"}, discoveryRequests(api))
		})
	}
}

// Several types behind a beta version are each read, with discovery asked once,
// also when a kind of Options.Kinds asked for it already.
func TestFetch_ServedVersion_SeveralTypesAskOnce(t *testing.T) {
	const (
		claims    = "/apis/resource.k8s.io/v1/namespaces/default/resourceclaims"
		templates = "/apis/resource.k8s.io/v1/namespaces/default/resourceclaimtemplates"
	)
	versions := `{"version":"v1beta1","resources":[
{"resource":"resourceclaims","responseKind":{"kind":"ResourceClaim"},"scope":"Namespaced","verbs":["list"]},
{"resource":"resourceclaimtemplates","responseKind":{"kind":"ResourceClaimTemplate"},"scope":"Namespaced",
 "verbs":["list"]}]}`
	for name, kinds := range map[string][]schema.GroupKind{
		"asked for the 404s":        nil,
		"asked for a kind to start": {kind(gatewayAPI, "Gateway")},
	} {
		t.Run(name, func(t *testing.T) {
			api, conn := newAPIServer(t, map[string]http.HandlerFunc{
				claims: notFound(), templates: notFound(),
				"/apis": apiGroups([2]string{resourceAPI, versions}),
			})

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default", Kinds: kinds})
			require.NoError(t, err)

			assert.Empty(t, result.Skipped)
			assert.Subset(t, orderedNames(result.Objects), []string{
				strings.Replace(claims, "/v1/", "/v1beta1/", 1),
				strings.Replace(templates, "/v1/", "/v1beta1/", 1),
			})
			assert.Equal(t, []string{"/api", "/apis"}, discoveryRequests(api))
		})
	}
}

// The kinds of the Gateway API are not in the table: an install that has them
// only below v1 is read at what it serves.
func TestFetch_Kinds_BelowV1(t *testing.T) {
	_, conn := newAPIServer(t, map[string]http.HandlerFunc{
		"/apis": apiGroups([2]string{gatewayAPI, `{"version":"v1beta1","resources":[
{"resource":"referencegrants","responseKind":{"kind":"ReferenceGrant"},"scope":"Namespaced","verbs":["list"]}]},
{"version":"v1alpha2","resources":[
{"resource":"grpcroutes","responseKind":{"kind":"GRPCRoute"},"scope":"Namespaced","verbs":["list"]}]}`}),
	})
	wanted := []schema.GroupKind{kind(gatewayAPI, "GRPCRoute"), kind(gatewayAPI, "ReferenceGrant")}

	result, err := Fetch(context.Background(), conn, Options{Namespace: "default", Kinds: wanted})
	require.NoError(t, err)

	assert.Empty(t, result.Skipped)
	assert.Subset(t, result.Listed, wanted)
	assert.Subset(t, orderedNames(result.Objects), []string{
		"/apis/gateway.networking.k8s.io/v1alpha2/namespaces/default/grpcroutes",
		"/apis/gateway.networking.k8s.io/v1beta1/namespaces/default/referencegrants",
	})
}
