package cluster

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
)

const (
	widgetGroup = "example.com"
	widgetList  = "/apis/example.com/v1/namespaces/default/widgets"

	widgetResource = `{"resource":"widgets","responseKind":{"kind":"Widget"},"scope":"Namespaced","verbs":["list"]}`
	// freshWidgets and staleWidgets are a version of a group as the aggregated
	// discovery writes it. A stale one that the server never read holds nothing.
	freshWidgets = `{"version":"v1","freshness":"Current","resources":[` + widgetResource + `]}`
	staleV1      = `{"version":"v1","freshness":"Stale"}`
)

// apiGroups answers /apis with one group for each name and its versions.
func apiGroups(groups ...[2]string) http.HandlerFunc {
	body := ""
	for i, g := range groups {
		if i > 0 {
			body += ","
		}
		body += `{"metadata":{"name":"` + g[0] + `"},"versions":[` + g[1] + `]}`
	}
	return writeRaw(`{"kind":"APIGroupDiscoveryList","apiVersion":"apidiscovery.k8s.io/v2","items":[` + body + `]}`)
}

func TestFetch_Kinds_StaleDiscovery(t *testing.T) {
	widget := kind(widgetGroup, "Widget")
	anyWidget := kind("", "Widget")
	const stale = "the server has no current discovery of "
	tests := []struct {
		name        string
		groups      http.HandlerFunc
		kinds       []schema.GroupKind
		notLookedUp []schema.GroupKind
		err         string
		// unsearched is the warning for a kind that is found and may be in more.
		unsearched string
		listed     bool
	}{
		{
			name:   "the group of the kind",
			groups: apiGroups([2]string{widgetGroup, staleV1}),
			kinds:  []schema.GroupKind{widget}, notLookedUp: []schema.GroupKind{widget},
			err: stale + "example.com/v1",
		},
		{
			name:   "a kind without a group and any stale group",
			groups: apiGroups([2]string{"metrics.k8s.io", `{"version":"v1beta1","freshness":"Stale"}`}),
			kinds:  []schema.GroupKind{anyWidget}, notLookedUp: []schema.GroupKind{anyWidget},
			err: stale + "metrics.k8s.io/v1beta1",
		},
		{
			name: "a version that may hold what the current one does not",
			groups: apiGroups([2]string{widgetGroup,
				`{"version":"v2","freshness":"Stale"},{"version":"v1","freshness":"Current"}`}),
			kinds: []schema.GroupKind{widget}, notLookedUp: []schema.GroupKind{widget},
			err: stale + "example.com/v2",
		},
		{
			name: "only the kinds that are not found",
			groups: apiGroups([2]string{widgetGroup, freshWidgets},
				[2]string{"other.example.com", staleV1}),
			kinds:       []schema.GroupKind{widget, kind("other.example.com", "Gadget")},
			notLookedUp: []schema.GroupKind{kind("other.example.com", "Gadget")},
			err:         stale + "other.example.com/v1",
			listed:      true,
		},
		{
			name:   "a name that cannot split the message",
			groups: apiGroups([2]string{`a\nb`, staleV1}),
			kinds:  []schema.GroupKind{anyWidget}, notLookedUp: []schema.GroupKind{anyWidget},
			err: stale + `a\nb/v1`,
		},
		{
			name: "found in a current version below a stale one",
			groups: apiGroups([2]string{widgetGroup,
				`{"version":"v2","freshness":"Stale"},` + freshWidgets}),
			kinds: []schema.GroupKind{widget}, listed: true,
		},
		{
			name: "a stale version that still holds the kind",
			groups: apiGroups([2]string{widgetGroup,
				`{"version":"v1","freshness":"Stale","resources":[` + widgetResource + `]}`}),
			kinds: []schema.GroupKind{widget}, listed: true,
		},
		{
			name:   "a stale group that is not the kind's",
			groups: apiGroups([2]string{"metrics.k8s.io", staleV1}),
			kinds:  []schema.GroupKind{widget},
		},
		{
			name: "a kind without a group that is found, and another group is stale",
			groups: apiGroups([2]string{widgetGroup, freshWidgets},
				[2]string{"metrics.k8s.io", staleV1}),
			kinds: []schema.GroupKind{anyWidget}, listed: true,
			unsearched: stale + "metrics.k8s.io/v1, which was not searched for Widget",
		},
		{
			name: "a kind without a group, found in a group that has a stale version",
			groups: apiGroups([2]string{widgetGroup,
				`{"version":"v2","freshness":"Stale"},` + freshWidgets}),
			kinds: []schema.GroupKind{anyWidget}, listed: true,
		},
		{
			name: "a kind with its group that is found, and another group is stale",
			groups: apiGroups([2]string{widgetGroup, freshWidgets},
				[2]string{"metrics.k8s.io", staleV1}),
			kinds: []schema.GroupKind{widget}, listed: true,
		},
		{
			name: "one kind found and one not, both without a group",
			groups: apiGroups([2]string{widgetGroup, freshWidgets},
				[2]string{`a\nb`, staleV1}),
			kinds:       []schema.GroupKind{anyWidget, kind("", "Gadget")},
			notLookedUp: []schema.GroupKind{kind("", "Gadget")},
			err:         stale + `a\nb/v1`,
			unsearched:  stale + `a\nb/v1, which was not searched for Widget`,
			listed:      true,
		},
		{
			name:        "two kinds behind one stale version name it once",
			groups:      apiGroups([2]string{widgetGroup, staleV1}),
			kinds:       []schema.GroupKind{anyWidget, kind("", "Gadget")},
			notLookedUp: []schema.GroupKind{anyWidget, kind("", "Gadget")},
			err:         stale + "example.com/v1",
		},
		{
			name:   "a current group that lacks the kind",
			groups: apiGroups([2]string{widgetGroup, `{"version":"v1","freshness":"Current"}`}),
			kinds:  []schema.GroupKind{widget},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, map[string]http.HandlerFunc{"/apis": tc.groups})

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default", Kinds: tc.kinds})
			require.NoError(t, err)

			assert.Equal(t, tc.listed, slices.Contains(result.Listed, widget), result.Listed)
			assert.Equal(t, tc.listed, slices.Contains(api.paths(), widgetList))
			assert.Nil(t, result.Skipped)
			assert.Equal(t, tc.notLookedUp, result.NotLookedUp)
			if tc.unsearched == "" {
				assert.Nil(t, result.Unsearched)
			} else {
				require.NotNil(t, result.Unsearched)
				assert.True(t, result.Unsearched.Stale())
				require.EqualError(t, result.Unsearched.Err, tc.unsearched)
			}
			if tc.err == "" {
				assert.Nil(t, result.Discovery)
				return
			}
			require.NotNil(t, result.Discovery)
			assert.Equal(t, "stale", result.Discovery.Reason)
			assert.True(t, result.Discovery.Stale())
			assert.False(t, result.Discovery.Forbidden())
			assert.EqualError(t, result.Discovery.Err, tc.err)
		})
	}
}

func TestFetch_Kinds_DiscoveryWithoutItems(t *testing.T) {
	tests := []struct {
		name       string
		document   string
		unreadable bool
	}{
		{name: "no items", document: `{"kind":"APIGroupDiscoveryList"}`, unreadable: true},
		{name: "null items", document: `{"kind":"APIGroupDiscoveryList","items":null}`, unreadable: true},
		{name: "empty items", document: `{"kind":"APIGroupDiscoveryList","items":[]}`},
	}
	widget := kind(widgetGroup, "Widget")
	for _, path := range []string{"/api", "/apis"} {
		for _, tc := range tests {
			t.Run(tc.name+" on "+path, func(t *testing.T) {
				_, conn := newAPIServer(t, map[string]http.HandlerFunc{path: writeRaw(tc.document)})

				result, err := Fetch(context.Background(), conn,
					Options{Namespace: "default", Kinds: []schema.GroupKind{widget}})
				require.NoError(t, err)

				if !tc.unreadable {
					assert.Nil(t, result.Discovery)
					assert.Nil(t, result.NotLookedUp)
					return
				}
				require.NotNil(t, result.Discovery)
				assert.Equal(t, "unreadable", result.Discovery.Reason)
				assert.Equal(t, []schema.GroupKind{widget}, result.NotLookedUp)
			})
		}
	}
}

// A 404 that an unreadable discovery cannot confirm is a failed read.
func TestFetch_NotFound_DiscoveryWithoutItems(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelDebug)
	_, conn := newAPIServer(t, map[string]http.HandlerFunc{
		"/apis/autoscaling/v2/namespaces/default/horizontalpodautoscalers": notFound(),
		"/apis": writeRaw(`{"kind":"APIGroupDiscoveryList"}`),
	})

	result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})
	require.NoError(t, err)

	assert.Equal(t, []string{"HorizontalPodAutoscaler 404"}, skippedReasons(result.Skipped))
	require.Len(t, logs.At(slog.LevelDebug), 1)
	assert.Equal(t, "unreadable", logs.At(slog.LevelDebug)[0].Attrs["reason"])
}

func TestFetch_CauseThatIsNotAURLErrorStaysOnOneLine(t *testing.T) {
	plain := errors.New("the decoder gave up")
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "line breaks and control characters", err: errors.New("a\nError: b\x1b[2J"), want: `a\nError: b\x1b[2J`},
		{name: "nothing to escape", err: plain, want: plain.Error()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := newFakeClient()
			failList(client, "secrets", tc.err)

			result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
			require.NoError(t, err)

			require.Len(t, result.Skipped, 1)
			require.EqualError(t, result.Skipped[0].Err, tc.want)
			if tc.want == tc.err.Error() {
				assert.ErrorIs(t, result.Skipped[0].Err, tc.err, "an error with nothing to escape is kept")
			}
		})
	}
}

// resourceAPI is the group of the claims that dynamic resource allocation uses.
const (
	resourceAPI = "resource.k8s.io"
	storageAPI  = "storage.k8s.io"
)

func TestFetch_AllocationKinds(t *testing.T) {
	const (
		claims     = "/apis/resource.k8s.io/v1/namespaces/default/resourceclaims"
		templates  = "/apis/resource.k8s.io/v1/namespaces/default/resourceclaimtemplates"
		attributes = "/apis/storage.k8s.io/v1/volumeattributesclasses"
	)
	claim, template := kind(resourceAPI, "ResourceClaim"), kind(resourceAPI, "ResourceClaimTemplate")
	class := kind(storageAPI, "VolumeAttributesClass")

	t.Run("one namespace reads the claims and not the class", func(t *testing.T) {
		api, conn := newAPIServer(t, nil)

		result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})
		require.NoError(t, err)

		assert.Subset(t, result.Listed, []schema.GroupKind{claim, template})
		assert.NotContains(t, result.Listed, class)
		assert.Subset(t, api.paths(), []string{claims, templates})
		assert.NotContains(t, api.paths(), attributes)
	})

	t.Run("all namespaces reads the class", func(t *testing.T) {
		api, conn := newAPIServer(t, nil)

		result, err := Fetch(context.Background(), conn, Options{AllNamespaces: true})
		require.NoError(t, err)

		assert.Subset(t, result.Listed, []schema.GroupKind{claim, template, class})
		assert.Contains(t, api.paths(), attributes)
	})

	t.Run("a server without them stays quiet", func(t *testing.T) {
		_, conn := newAPIServer(t, map[string]http.HandlerFunc{
			"/apis/resource.k8s.io/v1/resourceclaims":         notFound(),
			"/apis/resource.k8s.io/v1/resourceclaimtemplates": notFound(),
			attributes: notFound(),
		})

		result, err := Fetch(context.Background(), conn, Options{AllNamespaces: true})
		require.NoError(t, err)

		assert.Nil(t, result.Skipped)
		assert.NotContains(t, result.Listed, claim)
		assert.NotContains(t, result.Listed, template)
		assert.NotContains(t, result.Listed, class)
	})

	t.Run("a failed read is skipped", func(t *testing.T) {
		_, conn := newAPIServer(t, map[string]http.HandlerFunc{claims: status(http.StatusInternalServerError, "down")})

		result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})
		require.NoError(t, err)

		assert.Equal(t, []string{"ResourceClaim 500"}, skippedReasons(result.Skipped))
	})
}
