package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
	"github.com/HMetcalfeW/cartographer/internal/printable"
)

const (
	// badSelectorYAML makes pkg/dependency warn about input that it ignores.
	badSelectorYAML = `apiVersion: v1
kind: Service
metadata: {name: api, namespace: shop}
spec: {selector: {tier: 1}}
`
	badSelectorLine = `level=WARN msg="Ignoring invalid selector" id=shop/Service/api ` +
		`error=".spec.selector is a mapping with a value that is not a string; quote numbers and booleans"`
	loneNotice = "warning: no links found among 1 resource\n"
)

var (
	// hostileRunes are written as their escapes, which YAML reads too.
	hostileRunes = []struct{ name, char, escape string }{
		{name: "DEL", char: "\x7f", escape: `\x7f`},
		{name: "escape", char: "\x1b", escape: `\x1b`},
		{name: "line feed", char: "\n", escape: `\n`},
		{name: "carriage return", char: "\r", escape: `\r`},
		{name: "C1 control", char: "\u009b", escape: `\u009b`},
		{name: "right-to-left override", char: "\u202e", escape: `\u202e`},
		{name: "zero-width space", char: "\u200b", escape: `\u200b`},
		{name: "line separator", char: "\u2028", escape: `\u2028`},
	}
)

// assertPrintable fails unless text holds only printable runes and line feeds,
// and returns its lines.
func assertPrintable(t *testing.T, text string) []string {
	t.Helper()
	require.True(t, strings.HasSuffix(text, "\n"), "%q", text)
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for _, line := range lines {
		assert.Equal(t, printable.Text(line), line, "%q", line)
	}
	return lines
}

// listsAllBut answers every list with one object, and refuses the resource.
func listsAllBut(resource string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/"+resource) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, heldList)
	}
}

func TestMain_Logging(t *testing.T) {
	lone := writeTestInput(t, loneConfigMapYAML)

	tests := []struct {
		name      string
		flags     []string
		wantWarn  bool
		wantDebug bool
	}{
		{name: "default shows warnings only", wantWarn: true},
		{name: "-q hides a warning", flags: []string{"-q"}},
		{name: "--quiet hides a warning", flags: []string{"--quiet"}},
		{name: "-v shows debug lines", flags: []string{"-v"}, wantWarn: true, wantDebug: true},
		{name: "--verbose shows debug lines", flags: []string{"--verbose"}, wantWarn: true, wantDebug: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, "", append([]string{"analyze", lone, "-o", "dot"}, tt.flags...)...)

			require.Equal(t, 0, code)
			assert.Contains(t, stdout, "digraph")
			assert.NotContains(t, stdout, "level=")
			assert.Equal(t, tt.wantWarn, strings.Contains(stderr, loneNotice), stderr)
			assert.Equal(t, tt.wantDebug, strings.Contains(stderr, `level=DEBUG msg="Generated DOT graph" nodes=0 edges=0`), stderr)
			assert.Equal(t, tt.wantDebug, strings.Contains(stderr, "level=DEBUG"), stderr)
			assert.NotContains(t, stderr, "level=INFO")
		})
	}
}

func TestMain_LibraryWarning(t *testing.T) {
	manifest := writeTestInput(t, badSelectorYAML)

	tests := []struct {
		name  string
		flags []string
		want  bool
	}{
		{name: "shown by default", want: true},
		{name: "hidden by -q", flags: []string{"-q"}},
		{name: "shown with -v", flags: []string{"-v"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := run(t, "", append([]string{"analyze", manifest}, tt.flags...)...)

			require.Equal(t, 0, code, stderr)
			assert.Equal(t, tt.want, strings.Contains(stderr, badSelectorLine+"\n"), stderr)
		})
	}

	t.Run("the whole of stderr", func(t *testing.T) {
		_, _, stderr := run(t, "", "analyze", manifest)

		assert.Equal(t, badSelectorLine+"\n"+loneNotice, stderr)
	})
}

// A line is its level, its message and its attributes: no time and no function
// name, and no progress messages.
func TestMain_VerboseLines(t *testing.T) {
	manifest := writeTestInput(t, badSelectorYAML+"---\n"+multiResourceYAML)
	config := writeTestInput(t, "exclude:\n  kinds: []\n")

	tests := []struct {
		name string
		run  func(t *testing.T) (code int, stderr string)
		want string
	}{
		{
			name: "files",
			run: func(t *testing.T) (int, string) {
				t.Helper()
				code, _, stderr := run(t, "", "analyze", manifest, "--config", config, "-v")
				return code, stderr
			},
			want: `level=DEBUG msg="Using config file" path=` + config + "\n",
		},
		{
			name: "a drawn tree",
			run: func(t *testing.T) (int, string) {
				t.Helper()
				code, _, stderr := run(t, "", "analyze", manifest, "-v")
				return code, stderr
			},
			want: `level=DEBUG msg="Generated tree" lines=`,
		},
		{
			name: "an SVG",
			run: func(t *testing.T) (int, string) {
				t.Helper()
				if !graphvizAvailable() {
					t.Skip("graphviz not installed")
				}
				code, stdout, stderr := run(t, "", "analyze", manifest, "-o", "svg", "--out", "-", "-v")
				assert.Contains(t, stdout, "<svg")
				assert.NotContains(t, stdout, "level=")
				return code, stderr
			},
			want: `level=DEBUG msg="GraphViz render complete" format=svg dotPath=`,
		},
		{
			name: "a cluster",
			run: func(t *testing.T) (int, string) {
				t.Helper()
				isolate(t)
				useCluster(t, "", listsAllBut("clusterrolebindings"))
				return runAnalyzeCluster("-v")
			},
			want: `level=DEBUG msg="Cannot list clusterrolebindings`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stderr := tt.run(t)

			require.Equal(t, 0, code, stderr)
			require.Contains(t, stderr, tt.want)
			for _, unwanted := range []string{
				"time=", "func=", "level=INFO",
				"Starting dependency analysis", "Finished building dependencies",
				"Loaded resources", "Built dependency graph", "Fetched ",
			} {
				assert.NotContains(t, stderr, unwanted)
			}
			for _, line := range assertPrintable(t, stderr) {
				assert.Regexp(t, `^(level=(DEBUG|WARN) msg=|warning: )`, line)
			}
		})
	}
}

func TestMain_ClusterScopeRefusal(t *testing.T) {
	const line = `level=DEBUG msg="Cannot list clusterrolebindings at cluster scope; ` +
		`cluster-level grants to this namespace's ServiceAccounts are not shown" ` +
		`gvr="rbac.authorization.k8s.io/v1, Resource=clusterrolebindings"` + "\n"

	tests := []struct {
		name  string
		flags []string
		want  bool
	}{
		{name: "not shown by default"},
		{name: "not shown with -q", flags: []string{"-q"}},
		{name: "shown with -v", flags: []string{"-v"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			useCluster(t, "", listsAllBut("clusterrolebindings"))

			code, stderr := runAnalyzeCluster(tt.flags...)

			require.Equal(t, 0, code, stderr)
			assert.Equal(t, tt.want, strings.Contains(stderr, line), stderr)
			assert.Equal(t, tt.want, strings.Contains(stderr, "Cannot list"), stderr)
		})
	}
}

func TestMain_LogEscapesManifestText(t *testing.T) {
	for _, tt := range hostileRunes {
		t.Run(tt.name, func(t *testing.T) {
			manifest := writeTestInput(t, fmt.Sprintf(`apiVersion: v1
kind: Service
metadata: {name: "api%[1]s", namespace: "shop%[1]s"}
spec: {selector: {"key%[1]s": web}}
`, tt.escape))

			code, _, stderr := run(t, "", "analyze", manifest)

			require.Equal(t, 0, code, stderr)
			lines := assertPrintable(t, stderr)
			require.Len(t, lines, 2, "the warning and the notice: %q", stderr)
			assert.Contains(t, lines[0], `level=WARN msg="Ignoring invalid selector" id=`)
			assert.Contains(t, lines[0], "shop"+tt.escape+"/Service/api"+tt.escape)
			// The error quotes the key, and the handler may quote the error.
			assert.Regexp(t, `key\\+`+regexp.QuoteMeta(tt.escape[1:]), lines[0])
		})
	}
}

func TestMain_LogEscapesConfigPaths(t *testing.T) {
	lone := writeTestInput(t, loneConfigMapYAML)

	for _, tt := range hostileRunes {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "dir"+tt.char+"end")
			require.NoError(t, os.Mkdir(dir, 0o700))
			writeFile(t, filepath.Join(dir, configName), localCluster)

			t.Run("named by --config", func(t *testing.T) {
				code, _, stderr := run(t, "", "analyze", lone, "-v", "--config", filepath.Join(dir, configName))

				require.Equal(t, 0, code, stderr)
				assertPrintable(t, stderr)
				assert.Regexp(t, `level=DEBUG msg="Using config file" path=.*dir`+regexp.QuoteMeta(tt.escape)+"end", stderr)
			})
			t.Run("found in the working directory", func(t *testing.T) {
				t.Chdir(dir)

				code, _, stderr := run(t, "", "analyze", lone)

				require.Equal(t, 0, code, stderr)
				lines := assertPrintable(t, stderr)
				require.Len(t, lines, 2, "%q", stderr)
				// The message quotes the path, and the handler quotes the message.
				assert.Regexp(t, `^level=WARN msg="Ignoring cluster settings in .*dir\\+`+
					regexp.QuoteMeta(tt.escape[1:])+"end", lines[0])
			})
		})
	}
}

// Every rune up to the general punctuation, which covers the controls, DEL, and
// the zero-width and bidirectional characters, wherever a line can carry it.
func TestBorrowLogger_WritesPrintableLines(t *testing.T) {
	var out bytes.Buffer
	var level slog.LevelVar
	t.Cleanup(borrowLogger(&out, &level))

	runes := []string{"\xff", "\ufeff", "\U000e0001"}
	for r := range rune(0x2100) {
		runes = append(runes, string(r))
	}
	for _, r := range runes {
		out.Reset()

		// No space, so that the handler has no other reason to quote.
		slog.Warn("m"+r, "k", "v"+r, "error", errors.New("e"+r), "bytes", []byte(r))

		text := out.String()
		require.Equal(t, 1, strings.Count(text, "\n"), "%q", text)
		require.Equal(t, printable.Text(strings.TrimSuffix(text, "\n"))+"\n", text, "%q", r)
	}
}

func TestBorrowLogger_Format(t *testing.T) {
	tests := []struct {
		name string
		log  func()
		want string
	}{
		{
			name: "printable text is left as it is",
			log:  func() { slog.Warn("m", "k", `a\b`, "l", "é✓") },
			want: `level=WARN msg=m k=a\b l=é✓` + "\n",
		},
		{
			name: "the record's time is left out",
			log:  func() { slog.Error("m") },
			want: "level=ERROR msg=m\n",
		},
		{
			name: "an attribute called time in a group is kept",
			log:  func() { slog.Warn("m", slog.Group("g", "time", 1)) },
			want: "level=WARN msg=m g.time=1\n",
		},
		{name: "info is below the default level", log: func() { slog.Info("m") }},
		{name: "debug is below the default level", log: func() { slog.Debug("m") }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			var level slog.LevelVar
			t.Cleanup(borrowLogger(&out, &level))

			tt.log()

			assert.Equal(t, tt.want, out.String())
		})
	}
}

// A logger that a library derives, as klog does to add values, keeps the lower
// standing of what it logs.
func TestBorrowLogger_DerivedLibraryLogger(t *testing.T) {
	derived := map[string]struct {
		logger func(*slog.Logger) *slog.Logger
		attrs  []any
	}{
		"with attributes": {logger: func(l *slog.Logger) *slog.Logger { return l.With("k", "v") }},
		"with a group": {
			logger: func(l *slog.Logger) *slog.Logger { return l.WithGroup("g") },
			attrs:  []any{"k", "v"},
		},
	}
	keys := map[string]string{"with attributes": "k=v", "with a group": "g.k=v"}

	tests := []struct {
		name  string
		level slog.Level // that of cartographer
		log   slog.Level // that of the library
		want  string     // the level written, none when empty
	}{
		{name: "an error is a warning", level: slog.LevelWarn, log: slog.LevelError, want: "WARN"},
		{name: "an error is hidden by -q", level: slog.LevelError, log: slog.LevelError},
		{name: "a warning is hidden by default", level: slog.LevelWarn, log: slog.LevelWarn},
		{name: "a warning is for --verbose", level: slog.LevelDebug, log: slog.LevelWarn, want: "DEBUG"},
		{name: "a verbose level is dropped", level: slog.LevelDebug, log: slog.LevelInfo - 1},
	}

	for kind, d := range derived {
		for _, tt := range tests {
			t.Run(kind+"/"+tt.name, func(t *testing.T) {
				var out bytes.Buffer
				handler := slog.NewTextHandler(&out, &slog.HandlerOptions{Level: tt.level, ReplaceAttr: withoutTime})

				d.logger(slog.New(libraryLogs{handler})).Log(context.Background(), tt.log, "m", d.attrs...)

				want := ""
				if tt.want != "" {
					want = "level=" + tt.want + " msg=m " + keys[kind] + "\n"
				}
				assert.Equal(t, want, out.String())
			})
		}
	}
}

func TestPrintableLines_ReportsAFailedWrite(t *testing.T) {
	reader, writer := io.Pipe()
	require.NoError(t, reader.Close())

	n, err := printableLines{writer}.Write([]byte("level=WARN msg=m\n"))

	require.ErrorIs(t, err, io.ErrClosedPipe)
	assert.Zero(t, n)
}

// panicking is a stdin that makes the command that reads it panic.
type panicking struct{}

func (panicking) Read([]byte) (int, error) { panic("stdin") }

// Main puts back slog's default logger and the log package's writer and flags,
// which slog.SetDefault changes too.
func TestMain_RestoresGlobals(t *testing.T) {
	runs := []struct {
		name     string
		args     []string
		wantCode int
		panics   bool
	}{
		{name: "after success", args: []string{"version", "--quiet"}},
		{name: "after an error", args: []string{"analyze", "no-such-file", "-v"}, wantCode: 2},
		{name: "after a usage error", args: []string{"--no-such-flag"}, wantCode: 2},
		{name: "after a panic", args: []string{"analyze", "-"}, panics: true},
	}
	callers := []struct {
		name    string
		prepare func(t *testing.T)
	}{
		{name: "slog's own default", prepare: func(*testing.T) {}},
		{name: "a caller's logger", prepare: func(t *testing.T) {
			t.Helper()
			logs := logtest.Capture(t, slog.LevelDebug)
			t.Cleanup(func() { assert.Empty(t, logs.Records(), "Main logs to its own stderr") })
			log.SetOutput(&bytes.Buffer{})
			log.SetFlags(log.Lshortfile | log.LUTC)
		}},
	}

	for _, caller := range callers {
		for _, tt := range runs {
			t.Run(caller.name+" "+tt.name, func(t *testing.T) {
				caller.prepare(t)
				logger, out, flags := slog.Default(), log.Writer(), log.Flags()

				if tt.panics {
					// Not isolate, which replaces the logger.
					require.PanicsWithValue(t, "stdin", func() {
						runWith(t, panicking{}, tt.args...)
					})
				} else {
					code, _, stderr := run(t, "", tt.args...)
					require.Equal(t, tt.wantCode, code, stderr)
				}

				assert.Same(t, logger, slog.Default())
				assert.Same(t, out, log.Writer())
				assert.Equal(t, flags, log.Flags())
			})
		}
	}
}
