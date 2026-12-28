package cmd

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// betaDiscovery is what Kubernetes 1.32 and 1.33 say of the kinds of
// allocation: each is served, and none at v1.
const betaDiscovery = `{"kind":"APIGroupDiscoveryList","apiVersion":"apidiscovery.k8s.io/v2","items":[
{"metadata":{"name":"resource.k8s.io"},"versions":[{"version":"v1beta1","resources":[
{"resource":"resourceclaims","responseKind":{"kind":"ResourceClaim"},"scope":"Namespaced","verbs":["list"]},
{"resource":"resourceclaimtemplates","responseKind":{"kind":"ResourceClaimTemplate"},"scope":"Namespaced",
 "verbs":["list"]}]}]},
{"metadata":{"name":"storage.k8s.io"},"versions":[{"version":"v1beta1","resources":[
{"resource":"volumeattributesclasses","responseKind":{"kind":"VolumeAttributesClass"},"scope":"Cluster",
 "verbs":["list"]}]}]}]}`

// serveBetaOnly makes a cluster that has items, serving the kinds of
// betaDiscovery at v1beta1 only. replies override its answers.
func serveBetaOnly(t *testing.T, items map[string]string, replies map[string]http.HandlerFunc) (asked func() []string) {
	t.Helper()
	missing := answer(http.StatusNotFound,
		`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"no","code":404}`)
	all := map[string]http.HandlerFunc{
		"/apis": answer(http.StatusOK, betaDiscovery),
		"/apis/resource.k8s.io/v1/resourceclaims":         missing,
		"/apis/resource.k8s.io/v1/resourceclaimtemplates": missing,
		"/apis/storage.k8s.io/v1/volumeattributesclasses": missing,
	}
	maps.Copy(all, replies)
	return serveCustom(t, items, all)
}

func TestAnalyzeCommand_Cluster_BetaOnlyKinds(t *testing.T) {
	for _, format := range drawnFormats {
		t.Run(format, func(t *testing.T) {
			needGraphviz(t, format)
			isolate(t)
			asked := serveBetaOnly(t, allocation(), nil)
			args := []string{"--cluster", "-A"}

			var output []byte
			if isImage(format) {
				output = analyzeToFile(t, format, args...)
				assertOpening(t, format, output)
			} else {
				code, stdout, stderr := call("", append([]string{"analyze", "-o", format}, args...)...)
				require.Equal(t, 0, code, stderr)
				assert.Empty(t, stderr)
				output = []byte(stdout)
			}

			assert.Subset(t, asked(), []string{
				"/apis/resource.k8s.io/v1beta1/resourceclaims",
				"/apis/resource.k8s.io/v1beta1/resourceclaimtemplates",
				"/apis/storage.k8s.io/v1beta1/volumeattributesclasses",
			})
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
				for _, name := range []string{"shared", "gpu", "gold"} {
					assert.Contains(t, string(output), name)
				}
			}
		})
	}
}

func TestCheckCommand_Cluster_BetaOnlyKinds(t *testing.T) {
	without := allocation()
	delete(without, "resourceclaims")

	t.Run("objects that are there are not reported", func(t *testing.T) {
		isolate(t)
		serveBetaOnly(t, allocation(), nil)

		code, stdout, stderr := call("", "check", "--cluster", "-A")

		require.Equal(t, 0, code, stdout+stderr)
		assert.Empty(t, stdout, "nothing is found or skipped")
		assert.Empty(t, stderr)
	})

	t.Run("a missing claim is found", func(t *testing.T) {
		isolate(t)
		serveBetaOnly(t, without, nil)

		code, stdout, stderr := call("", "check", "--cluster", "-A")

		require.Equal(t, exitFound, code, stderr)
		assert.Contains(t, stdout, "ResourceClaim/shared")
		assert.Contains(t, stdout, "1 broken reference\n")
	})

	t.Run("a served version that fails writes nothing", func(t *testing.T) {
		isolate(t)
		serveBetaOnly(t, allocation(), map[string]http.HandlerFunc{
			"/apis/resource.k8s.io/v1beta1/resourceclaims": answer(http.StatusInternalServerError,
				`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"down","code":500}`),
		})

		code, stdout, stderr := call("", "check", "--cluster", "-A")

		assert.Equal(t, exitError, code)
		assert.Empty(t, stdout)
		assert.Equal(t, partialError+"\tresourceclaims.resource.k8s.io: 500: down\n"+
			excludeHint+"ResourceClaim.resource.k8s.io\n", stderr)
	})
}

// The server authorizes before it routes, so a user without a grant is refused
// the kinds of allocation also where the server has no such group.
func TestCheckCommand_Cluster_RefusedKinds(t *testing.T) {
	refused := map[string]http.HandlerFunc{
		"/apis/resource.k8s.io/v1/resourceclaims":         forbidden(),
		"/apis/resource.k8s.io/v1/resourceclaimtemplates": forbidden(),
		"/apis/storage.k8s.io/v1/volumeattributesclasses": forbidden(),
	}

	t.Run("of kinds that the server does not have", func(t *testing.T) {
		isolate(t)
		absent := maps.Clone(refused)
		absent["/apis"] = answer(http.StatusOK, noDiscovery)
		serveBetaOnly(t, allocation(), absent)

		code, stdout, stderr := call("", "check", "--cluster", "-A")

		require.Equal(t, 0, code, stdout+stderr)
		assert.Empty(t, stderr)
		assert.Contains(t, stdout, "3 skipped (3 unread)")
	})

	t.Run("of kinds that the server has", func(t *testing.T) {
		isolate(t)
		serveBetaOnly(t, allocation(), refused)

		code, _, stderr := call("", "check", "--cluster", "-A")

		require.Equal(t, 0, code, stderr)
		assert.Equal(t, "warning: volumeattributesclasses.storage.k8s.io: forbidden\n"+
			"warning: resourceclaims.resource.k8s.io: forbidden\n"+
			"warning: resourceclaimtemplates.resource.k8s.io: forbidden\n", stderr)
	})
}

func TestCheckCommand_Cluster_UnconfirmedNotFound(t *testing.T) {
	down := answer(http.StatusInternalServerError,
		`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"down","code":500}`)
	const excluded = "VolumeAttributesClass.storage.k8s.io,ResourceClaim.resource.k8s.io," +
		"ResourceClaimTemplate.resource.k8s.io"

	t.Run("discovery fails", func(t *testing.T) {
		isolate(t)
		serveBetaOnly(t, allocation(), map[string]http.HandlerFunc{"/apis": down})

		code, stdout, stderr := call("", "check", "--cluster", "-A")

		assert.Equal(t, exitError, code)
		assert.Empty(t, stdout)
		// Excluding the kinds is not the only way out, so the failure that left
		// the 404 unconfirmed is named.
		const why = ": 404: no; whether the server has it is unknown, as discovery failed (500): down\n"
		assert.Equal(t, partialError+
			"\tvolumeattributesclasses.storage.k8s.io"+why+
			"\tresourceclaims.resource.k8s.io"+why+
			"\tresourceclaimtemplates.resource.k8s.io"+why+
			excludeHint+excluded+"\n", stderr)

		code, _, stderr = call("", "check", "--cluster", "-A", "--exclude", excluded)

		assert.Equal(t, 0, code, stderr)
	})

	t.Run("a server before 1.27", func(t *testing.T) {
		isolate(t)
		serveBetaOnly(t, allocation(), map[string]http.HandlerFunc{
			"/api": answer(http.StatusOK, `{"kind":"APIVersions","versions":["v1"]}`),
		})

		code, stdout, stderr := call("", "check", "--cluster", "-A")

		require.Equal(t, 0, code, stdout+stderr)
		assert.Empty(t, stderr)
	})
}

// onlyV2beta1 answers discovery as Kubernetes 1.27 to 1.29 do: in the older
// format unless the aggregated one is asked for as v2beta1.
func onlyV2beta1(aggregated http.HandlerFunc, without string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(strings.Split(r.Header.Get("Accept"), ","),
			"application/json;g=apidiscovery.k8s.io;v=v2beta1;as=APIGroupDiscoveryList") {
			aggregated(w, r)
			return
		}
		answer(http.StatusOK, without)(w, r)
	}
}

func TestCluster_OlderAggregatedDiscovery(t *testing.T) {
	commands := map[string]struct {
		args []string
		want string // in stdout
	}{
		"analyze": {args: []string{"analyze", "-o", "json"}, want: "shop/Issuer.pki.example.com/internal"},
		"check":   {args: []string{"check"}},
		"why":     {args: []string{"why", "Issuer/internal"}, want: "Certificate.pki.example.com/web"},
	}
	for name, command := range commands {
		t.Run(name, func(t *testing.T) {
			isolate(t)
			serveCustom(t, customShop(), map[string]http.HandlerFunc{
				"/api": onlyV2beta1(answer(http.StatusOK, noDiscovery), `{"kind":"APIVersions","versions":["v1"]}`),
				"/apis": onlyV2beta1(groupList(certificatesResource, issuersResource, clusterIssuersResource),
					`{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`),
			})

			code, stdout, stderr := call("", slices.Concat(command.args, []string{"--cluster", "-A"}, refsArgs(t))...)

			require.Equal(t, 0, code, stderr)
			assert.Empty(t, stderr)
			if command.want == "" {
				assert.Empty(t, stdout, "nothing is found or skipped")
				return
			}
			assert.Contains(t, stdout, command.want)
		})
	}
}
