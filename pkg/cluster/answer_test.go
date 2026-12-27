package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
)

const (
	errorPage = "<html>\n<body>\x1b[2J<h1>the proxy's error page</h1></body>\n</html>\n"
)

// reply answers with body as it stands. An empty contentType sends none, which
// client-go reads as text.
func reply(code int, contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Content-Type"] = nil
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func TestFetch_FailedAnswers(t *testing.T) {
	tests := []struct {
		name   string
		reply  http.HandlerFunc
		reason string
		// message is that of the error, and empty for none.
		message string
		// total is that of a run which listed nothing.
		total string
	}{
		{
			name: "HTML", reply: reply(http.StatusBadGateway, "text/html; charset=utf-8", errorPage),
			reason: "502", message: "502 Bad Gateway", total: "502 Bad Gateway",
		},
		{
			name: "plain text", reply: reply(http.StatusInternalServerError, "text/plain", errorPage),
			reason: "500", message: "500 Internal Server Error", total: "500 Internal Server Error",
		},
		{
			name: "no content type", reply: reply(http.StatusGatewayTimeout, "", errorPage),
			reason: "504", message: "504 Gateway Timeout", total: "504 Gateway Timeout",
		},
		{
			name: "JSON that is no Status", reply: reply(http.StatusServiceUnavailable, "application/json",
				`{"error":"the proxy's error page"}`),
			reason: "503", message: "503 Service Unavailable", total: "503 Service Unavailable",
		},
		{
			name: "a code without a text", reply: reply(599, "text/html", errorPage),
			reason: "599", message: "599", total: "599",
		},
		{
			name: "below 500", reply: reply(http.StatusNotAcceptable, "text/html", errorPage),
			reason: "406", message: "406 Not Acceptable", total: "406 Not Acceptable",
		},
		{
			name: "a refusal", reply: reply(http.StatusForbidden, "text/html", errorPage),
			reason: "forbidden", total: "403 Forbidden",
		},
		{
			name: "a Status", reply: status(http.StatusInternalServerError, "etcdserver: request timed out"),
			reason: "500", message: "etcdserver: request timed out", total: "etcdserver: request timed out",
		},
		{
			name: "a Status with line breaks", reply: status(http.StatusServiceUnavailable, "down\nforged"),
			reason: "503", message: `down\nforged`, total: `down\nforged`,
		},
		{
			name:   "a Status with other control characters",
			reply:  status(http.StatusServiceUnavailable, "down\r\x1b[2K\u2028forged"),
			reason: "503", message: `down\r\x1b[2K\u2028forged`, total: `down\r\x1b[2K\u2028forged`,
		},
		{
			name: "a Status with an empty message", reply: status(http.StatusServiceUnavailable, ""),
			reason: "503", message: "503 Service Unavailable", total: "503 Service Unavailable",
		},
		{
			name: "a Status that refuses", reply: status(http.StatusForbidden, "secrets is forbidden"),
			reason: "forbidden", total: "secrets is forbidden",
		},
	}
	check := func(t *testing.T, tc string, failed Skipped, reason string) {
		t.Helper()
		assert.Equal(t, reason, failed.Reason)
		if tc == "" {
			assert.NoError(t, failed.Err)
			return
		}
		require.Error(t, failed.Err)
		assert.Equal(t, tc, failed.Err.Error())
	}
	assertNoPage := func(t *testing.T, logs *logtest.Recorder) {
		t.Helper()
		for _, record := range logs.Records() {
			assert.NotContains(t, record.String(), "error page")
		}
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("one list", func(t *testing.T) {
				logs := logtest.Capture(t, slog.LevelDebug)
				_, conn := newAPIServer(t, map[string]http.HandlerFunc{
					"/api/v1/namespaces/default/secrets": tc.reply,
				})

				result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})
				require.NoError(t, err)

				require.Len(t, result.Skipped, 1)
				check(t, tc.message, result.Skipped[0], tc.reason)
				assertNoPage(t, logs)
			})
			t.Run("discovery", func(t *testing.T) {
				logs := logtest.Capture(t, slog.LevelDebug)
				_, conn := newAPIServer(t, map[string]http.HandlerFunc{"/apis": tc.reply})

				result, err := Fetch(context.Background(), conn, Options{
					Namespace: "default", Kinds: []schema.GroupKind{kind(certManager, "Certificate")},
				})
				require.NoError(t, err)

				require.NotNil(t, result.Discovery)
				check(t, tc.message, *result.Discovery, tc.reason)
				assertNoPage(t, logs)
			})
			t.Run("every list", func(t *testing.T) {
				server := httptest.NewServer(tc.reply)
				t.Cleanup(server.Close)

				_, err := Fetch(context.Background(), connectTo(t, server.URL), Options{AllNamespaces: true})

				require.Error(t, err)
				assert.Equal(t, "failed to list any resource type (24 failed): failed to list deployments: "+tc.total,
					err.Error())
			})
		})
	}

	// The HTTP code of the answer to a list is not at hand.
	t.Run("a list with a Status without a code or a message", func(t *testing.T) {
		_, conn := newAPIServer(t, map[string]http.HandlerFunc{
			"/api/v1/namespaces/default/secrets": reply(http.StatusServiceUnavailable, "application/json",
				`{"kind":"Status","apiVersion":"v1","status":"Failure"}`),
		})

		result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})
		require.NoError(t, err)

		require.Len(t, result.Skipped, 1)
		check(t, "the server gave no message", result.Skipped[0], "0")
	})

	t.Run("an error page where a type is not served", func(t *testing.T) {
		_, conn := newAPIServer(t, map[string]http.HandlerFunc{
			ingressesPath: reply(http.StatusNotFound, "text/html", errorPage),
		})

		result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

		require.NoError(t, err)
		assert.Empty(t, result.Skipped)
	})

	t.Run("an error page for a kind of the core group", func(t *testing.T) {
		logs := logtest.Capture(t, slog.LevelDebug)
		_, conn := newAPIServer(t, map[string]http.HandlerFunc{
			"/api/v1/namespaces/default/secrets": reply(http.StatusNotFound, "text/html", errorPage),
		})

		result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

		require.NoError(t, err)
		require.Len(t, result.Skipped, 1)
		check(t, "404 Not Found", result.Skipped[0], "404")
		assertNoPage(t, logs)
	})
}

func TestFetch_UndecodableAnswers(t *testing.T) {
	const fixed = "the answer cannot be decoded"
	tests := []struct {
		name        string
		contentType string
		body        string
	}{
		{name: "an HTML page", contentType: "text/html", body: errorPage},
		{name: "an HTML page called JSON", contentType: "application/json", body: errorPage},
		{name: "a page without a content type", body: errorPage},
		{name: "no body", contentType: "application/json"},
		{name: "a cut document", contentType: "application/json", body: `{"kind":"List","items":[`},
		{name: "a string", contentType: "application/json", body: `"error page"`},
		{name: "items of the wrong type", contentType: "application/json", body: `{"kind":"List","items":"error page"}`},
		{name: "a kind that is no string", contentType: "application/json", body: `{"kind":1}`},
	}
	check := func(t *testing.T, failed Skipped) {
		t.Helper()
		assert.Equal(t, "unreadable", failed.Reason)
		require.ErrorIs(t, failed.Err, errUndecodable)
		assert.Equal(t, fixed, failed.Err.Error())
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			answer := reply(http.StatusOK, tc.contentType, tc.body)
			t.Run("one list", func(t *testing.T) {
				_, conn := newAPIServer(t, map[string]http.HandlerFunc{"/api/v1/namespaces/default/secrets": answer})

				result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

				require.NoError(t, err)
				require.Len(t, result.Skipped, 1)
				check(t, result.Skipped[0])
			})
			t.Run("discovery", func(t *testing.T) {
				_, conn := newAPIServer(t, map[string]http.HandlerFunc{"/apis": answer})

				result, err := Fetch(context.Background(), conn, Options{
					Namespace: "default", Kinds: []schema.GroupKind{kind(certManager, "Certificate")},
				})

				require.NoError(t, err)
				require.NotNil(t, result.Discovery)
				check(t, *result.Discovery)
			})
			t.Run("every list", func(t *testing.T) {
				server := httptest.NewServer(answer)
				t.Cleanup(server.Close)

				_, err := Fetch(context.Background(), connectTo(t, server.URL), Options{AllNamespaces: true})

				require.ErrorIs(t, err, errUndecodable)
				assert.Equal(t, "failed to list any resource type (24 failed): failed to list deployments: "+fixed,
					err.Error())
			})
		})
	}

	t.Run("a document without a kind", func(t *testing.T) {
		server := httptest.NewServer(reply(http.StatusOK, "application/json", `{"page":"the proxy's error page"}`))
		t.Cleanup(server.Close)

		_, err := Fetch(context.Background(), connectTo(t, server.URL), Options{Namespace: "default"})

		require.ErrorIs(t, err, errUndecodable)
		assert.NotContains(t, err.Error(), "error page")
	})

	t.Run("an older discovery document is unsupported, not unreadable", func(t *testing.T) {
		_, conn := newAPIServer(t, map[string]http.HandlerFunc{
			"/apis": writeRaw(`{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`),
		})

		result, err := Fetch(context.Background(), conn, Options{
			Namespace: "default", Kinds: []schema.GroupKind{kind(certManager, "Certificate")},
		})

		require.NoError(t, err)
		require.NotNil(t, result.Discovery)
		assert.Equal(t, "unsupported", result.Discovery.Reason)
	})
}

// A document without items is no list, though apimachinery reads it as an empty
// one.
func TestFetch_AnswerWithoutItems(t *testing.T) {
	const secrets = "/api/v1/namespaces/default/secrets"
	failed := []struct {
		name string
		body string
	}{
		{name: "the answer of a sign-in page", body: `{"kind":"Login","apiVersion":"v1"}`},
		{name: "a Status with a code of 404", body: `{"kind":"Status","apiVersion":"v1","status":"Failure","code":404}`},
		{name: "a list without items", body: `{"kind":"List","apiVersion":"v1","metadata":{}}`},
		{name: "items in another case", body: `{"kind":"List","apiVersion":"v1","Items":[]}`},
		{name: "items further down", body: `{"kind":"List","apiVersion":"v1","metadata":{"items":[]}}`},
	}
	for _, tc := range failed {
		t.Run(tc.name, func(t *testing.T) {
			answer := reply(http.StatusOK, "application/json", tc.body)
			t.Run("one list", func(t *testing.T) {
				_, conn := newAPIServer(t, map[string]http.HandlerFunc{secrets: answer})

				result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

				require.NoError(t, err)
				assert.Equal(t, []string{"Secret unreadable"}, skippedReasons(result.Skipped))
				assert.NotContains(t, result.Listed, kind("", "Secret"))
			})
			t.Run("the second page", func(t *testing.T) {
				_, conn := newAPIServer(t, map[string]http.HandlerFunc{
					secrets: func(w http.ResponseWriter, r *http.Request) {
						if r.URL.Query().Get("continue") != "" {
							answer(w, r)
							return
						}
						writeList(w, "page-2", "first")
					},
				})

				result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

				require.NoError(t, err)
				assert.Equal(t, []string{"Secret unreadable"}, skippedReasons(result.Skipped))
				assert.NotContains(t, orderedNames(result.Objects), "first")
			})
			t.Run("every list", func(t *testing.T) {
				server := httptest.NewServer(answer)
				t.Cleanup(server.Close)

				result, err := Fetch(context.Background(), connectTo(t, server.URL), Options{AllNamespaces: true})

				require.ErrorIs(t, err, errUndecodable)
				assert.Zero(t, result)
			})
		})
	}

	empty := []struct {
		name string
		body string
	}{
		{name: "no items", body: `{"kind":"List","apiVersion":"v1","items":[]}`},
		{name: "null items", body: `{"kind":"List","apiVersion":"v1","items":null}`},
	}
	for _, tc := range empty {
		t.Run(tc.name, func(t *testing.T) {
			_, conn := newAPIServer(t, map[string]http.HandlerFunc{
				secrets: reply(http.StatusOK, "application/json", tc.body),
			})

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

			require.NoError(t, err)
			assert.Empty(t, result.Skipped)
			assert.Contains(t, result.Listed, kind("", "Secret"))
		})
	}
}

// The CBOR that a feature gate of client-go adds would pass the check of a list
// by.
func TestAnswerSerializer_JSONOnly(t *testing.T) {
	codecs := serializer.NewCodecFactory(runtime.NewScheme())
	require.Greater(t, len(codecs.SupportedMediaTypes()), 1)

	got := answerSerializer{codecs}.SupportedMediaTypes()

	require.Len(t, got, 1)
	assert.Equal(t, runtime.ContentTypeJSON, got[0].MediaType)
	assert.IsType(t, listDecoder{}, got[0].Serializer)
}

func TestWithoutAnswer(t *testing.T) {
	var syntax *json.SyntaxError
	require.ErrorAs(t, json.Unmarshal([]byte("<html>"), &struct{}{}), &syntax)
	unchanged := []struct {
		name string
		err  error
	}{
		{name: "not from an answer", err: errors.New("first\nsecond")},
		{name: "a Status on one line", err: apierrors.NewServiceUnavailable("backend down")},
		{name: "a refusal", err: apierrors.NewForbidden(schema.GroupResource{}, "", errors.New("no"))},
		{name: "a Status that reads like a decoder", err: apierrors.NewServiceUnavailable("serializer for x")},
		{name: "a sign-in that could not be decoded", err: &url.Error{Op: "Get", URL: "https://host", Err: syntax}},
	}
	for _, tt := range unchanged {
		t.Run(tt.name, func(t *testing.T) {
			assert.Same(t, tt.err, withoutAnswer(tt.err, 0))
		})
	}

	t.Run("the cause that holds the body goes with it", func(t *testing.T) {
		from := apierrors.NewGenericServerResponse(http.StatusBadGateway, http.MethodGet,
			schema.GroupResource{Resource: "secrets"}, "", errorPage, 0, true)

		var got *apierrors.StatusError
		require.ErrorAs(t, withoutAnswer(from, 0), &got)

		assert.Nil(t, got.ErrStatus.Details)
		assert.Equal(t, int32(http.StatusBadGateway), got.ErrStatus.Code)
		assert.Equal(t, "502 Bad Gateway", got.ErrStatus.Message)
		assert.True(t, apierrors.IsInternalError(got), "the reason stays")
	})

	t.Run("a code that the Status has stays", func(t *testing.T) {
		from := apierrors.NewServiceUnavailable("backend down")

		assert.Same(t, from, withoutAnswer(from, http.StatusBadGateway))
	})

	t.Run("a missing kind", func(t *testing.T) {
		assert.Same(t, errUndecodable, withoutAnswer(runtime.NewMissingKindErr(errorPage), 0))
	})
}

// processStderr records what is written to the process's stderr, which is where
// client-go's klog writes.
func processStderr(t *testing.T) (read func() string) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	require.NoError(t, err)
	saved := os.Stderr
	os.Stderr = file
	t.Cleanup(func() {
		os.Stderr = saved
		assert.NoError(t, file.Close())
	})
	return func() string {
		data, err := os.ReadFile(file.Name())
		require.NoError(t, err)
		return string(data)
	}
}

func TestFetch_WarningHeaders(t *testing.T) {
	const message = "Warning from the API server"
	tests := []struct {
		name    string
		headers []string
		level   slog.Level
		want    []string
	}{
		{name: "none", level: slog.LevelDebug},
		{
			name: "one text on every answer", level: slog.LevelDebug,
			headers: []string{`299 - "old version"`}, want: []string{"old version"},
		},
		{
			name: "each text once", level: slog.LevelDebug,
			headers: []string{`299 - "old version", 299 - "old field"`, `299 - "old version"`},
			want:    []string{"old version", "old field"},
		},
		{name: "an empty text", level: slog.LevelDebug, headers: []string{`299 - ""`}},
		{name: "not above debug", level: slog.LevelInfo, headers: []string{`299 - "old version"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := logtest.Capture(t, tt.level)
			api := &apiServer{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for _, header := range tt.headers {
					w.Header().Add("Warning", header)
				}
				api.ServeHTTP(w, r)
			}))
			t.Cleanup(server.Close)
			klog := processStderr(t)
			opts := Options{Namespace: "default", Kinds: []schema.GroupKind{kind(certManager, "Certificate")}}
			texts := func() []string {
				var found []string
				for _, record := range logs.Records() {
					if record.Message == message {
						assert.Equal(t, slog.LevelDebug, record.Level)
						found = append(found, record.Attrs["text"].(string))
					}
				}
				return found
			}

			_, err := Fetch(context.Background(), connectTo(t, server.URL), opts)
			require.NoError(t, err)

			require.Greater(t, len(api.paths()), 1)
			assert.ElementsMatch(t, tt.want, texts())
			assert.Empty(t, klog())
			assert.Empty(t, strings.Join(logs.Messages(slog.LevelWarn), "\n"))

			// Once is once per Connection, not for the life of the process.
			_, err = Fetch(context.Background(), connectTo(t, server.URL), opts)
			require.NoError(t, err)
			assert.Len(t, texts(), 2*len(tt.want))
		})
	}
}
