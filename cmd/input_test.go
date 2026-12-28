package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// loadInput loads as a command does, with flags parsed from args.
func loadInput(t *testing.T, cfg config, stdin, path string, args ...string) *input {
	t.Helper()
	opts := &inputOptions{}
	cmd := &cobra.Command{}
	opts.addFlags(cmd)
	require.NoError(t, cmd.ParseFlags(args))
	require.NoError(t, opts.validate(path))

	in, err := opts.load(t.Context(), cfg, strings.NewReader(stdin), path)

	require.NoError(t, err)
	return in
}

func nodeIDs(g *dependency.Graph) []string {
	ids := make([]string, len(g.Nodes))
	for i, n := range g.Nodes {
		ids[i] = n.ID()
	}
	return ids
}

// excluded answers for the full graph what graph does.
func TestInput_Graphs(t *testing.T) {
	tests := []struct {
		name string
		cfg  excludeConfig
		args []string
		// excluded lists the nodes of the full graph that excluded reports.
		excluded []string
		// orphaned are dropped too: only excluded objects referred to them.
		orphaned []string
	}{
		{
			name:     "default",
			excluded: []string{"default/Pod/owned-pod", "default/ReplicaSet/web-owned-rs"},
			orphaned: []string{"default/Secret/only-owned"},
		},
		{
			name: "kinds from the config",
			cfg:  excludeConfig{Kinds: []string{"secret"}},
			excluded: []string{
				"default/Secret/creds", "default/Secret/only-owned",
			},
		},
		{
			name:     "a name",
			args:     []string{"--exclude", "Secret/only-*"},
			excluded: []string{"default/Secret/only-owned"},
		},
		{name: "nothing", args: []string{"--exclude", ""}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := loadInput(t, config{Exclude: tt.cfg}, controllersYAML, "", tt.args...)

			full := in.fullGraph()
			drawn := in.graph()

			assert.Len(t, full.Nodes, 7, "the full graph leaves nothing out")
			var excluded, kept []string
			for _, n := range full.Nodes {
				if in.excluded(full, n.Ref) {
					excluded = append(excluded, n.ID())
					continue
				}
				kept = append(kept, n.ID())
			}
			assert.ElementsMatch(t, tt.excluded, excluded)
			assert.ElementsMatch(t, kept, append(nodeIDs(drawn), tt.orphaned...))
		})
	}
}

func TestInput_Graphs_KindWithGroup(t *testing.T) {
	in := loadInput(t, config{}, twoGroupsYAML, "", "--exclude", "Certificate.cert-manager.io")

	full := in.fullGraph()
	var kept []string
	for _, n := range full.Nodes {
		if !in.excluded(full, n.Ref) {
			kept = append(kept, n.ID())
		}
	}

	assert.Len(t, full.Nodes, 4)
	assert.Len(t, kept, 3)
	assert.ElementsMatch(t, kept, nodeIDs(in.graph()))
}

// A pattern that matches nothing is looked up in the full graph too. Build logs
// what is malformed, so building that one again would repeat the warning.
func TestInput_FullGraph_WarnsOnce(t *testing.T) {
	const malformed = "apiVersion: v1\nkind: Service\nmetadata: {name: bad}\nspec: {selector: {app: [x]}}\n"

	for _, args := range [][]string{{"analyze", "--focus", "nope"}, {"why", "nope"}, {"why", "Service/bad"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_, _, stderr := run(t, malformed, args...)

			assert.Equal(t, 1, strings.Count(stderr, "Ignoring invalid selector"), stderr)
		})
	}
}

func TestInputOptions_Load(t *testing.T) {
	dir := writeDir(t, map[string]string{"a.yaml": multiResourceYAML, "values.yaml": valuesYAML})
	file := filepath.Join(dir, "a.yaml")

	t.Run("file", func(t *testing.T) {
		in := loadInput(t, config{}, "", file)

		assert.Equal(t, "a.yaml", in.title)
		assert.Len(t, in.objs, 3)
		assert.Empty(t, in.notices)
		assert.Nil(t, in.listed)
		assert.Equal(t, "default", in.defaultNamespace)
	})

	t.Run("directory written as a dot", func(t *testing.T) {
		t.Chdir(dir)

		in := loadInput(t, config{}, "", ".")

		assert.Equal(t, filepath.Base(dir), in.title)
		assert.Equal(t, []string{"values.yaml: document 1: missing kind"}, in.notices)
		assert.Nil(t, in.listed)
	})

	t.Run("stdin, unfiltered", func(t *testing.T) {
		in := loadInput(t, config{}, controllersYAML, "-", "-n", "shop", "--exclude", "Pod")

		assert.Equal(t, "stdin", in.title)
		assert.Len(t, in.objs, 6)
		assert.Equal(t, "shop", in.defaultNamespace)
	})

	t.Run("cluster", func(t *testing.T) {
		isolate(t)
		serveCluster(t, func(resource string) int {
			if resource == "secrets" {
				return 403
			}
			return 200
		})

		in := loadInput(t, config{}, "", "", "--cluster", "-n", "prod")

		assert.Equal(t, "x", in.title)
		assert.Equal(t, "prod", in.defaultNamespace)
		assert.Equal(t, []string{"secrets: forbidden"}, in.notices)
		assert.NotEmpty(t, in.listed)
		assert.NotEmpty(t, in.objs)
	})

	t.Run("cluster, in the namespace of the context", func(t *testing.T) {
		isolate(t)
		serveCluster(t, func(string) int { return 200 })
		kubeconfig := os.Getenv("KUBECONFIG")
		data, err := os.ReadFile(kubeconfig)
		require.NoError(t, err)
		writeFile(t, kubeconfig, strings.Replace(string(data), "user: u}", "user: u, namespace: shop}", 1))

		in := loadInput(t, config{}, "", "", "--cluster")

		assert.Equal(t, "shop", in.defaultNamespace)
	})

	t.Run("invalid config entry", func(t *testing.T) {
		_, err := (&inputOptions{}).load(t.Context(),
			config{Exclude: excludeConfig{Names: []string{"a//b"}}}, unread{t}, "-")

		assert.EqualError(t, err, `exclude.names: invalid pattern "a//b": empty part`)
	})
}

func TestSplitList(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		want   []string
	}{
		{name: "none"},
		{name: "only separators and blanks", values: []string{"", " \t,\r\n, "}},
		{name: "commas and line breaks", values: []string{"a,b\nc\r\nd", "e"}, want: []string{"a", "b", "c", "d", "e"}},
		{name: "spaces and tabs around", values: []string{" a ,\tb\t"}, want: []string{"a", "b"}},
		{name: "a space inside stays", values: []string{"a b"}, want: []string{"a b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, splitList(tt.values))
		})
	}
}

func TestIsTerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { _ = null.Close() })
	file, err := os.Open(writeTestInput(t, multiResourceYAML))
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	read, write, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = read.Close(); _ = write.Close() })
	closed, err := os.Open(os.DevNull)
	require.NoError(t, err)
	require.NoError(t, closed.Close())

	tests := []struct {
		name string
		in   io.Reader
		want bool
	}{
		{name: "a character device", in: terminal{}, want: true},
		{name: "the null device", in: null},
		{name: "a file", in: file},
		{name: "a pipe", in: read},
		{name: "a closed file", in: closed},
		{name: "a reader that is no file", in: strings.NewReader("")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isTerminal(tt.in))
		})
	}
}

func TestInputOptions_Read(t *testing.T) {
	skipping := writeDir(t, map[string]string{"a.yaml": controllersYAML, "kustomization.yaml": "resources: []\n"})

	// read runs the helper for paths, with stdin as given.
	read := func(t *testing.T, global *globalOptions, stdin string, paths ...string) ([]*input, string, error) {
		t.Helper()
		isolate(t)
		var stderr strings.Builder
		cmd := &cobra.Command{}
		cmd.SetContext(t.Context())
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetErr(&stderr)
		inputs, err := (&inputOptions{}).read(cmd, global, paths...)
		return inputs, stderr.String(), err
	}

	t.Run("each path in order, with its notices", func(t *testing.T) {
		inputs, stderr, err := read(t, &globalOptions{}, controllersYAML, "-", skipping)

		require.NoError(t, err)
		require.Len(t, inputs, 2)
		assert.Equal(t, "stdin", inputs[0].title)
		assert.Equal(t, filepath.Base(skipping), inputs[1].title)
		assert.Equal(t, 1, strings.Count(stderr, "warning: "), stderr)
	})

	t.Run("quiet prints no notices", func(t *testing.T) {
		_, stderr, err := read(t, &globalOptions{quiet: true}, "", skipping)

		require.NoError(t, err)
		assert.Empty(t, stderr)
	})

	t.Run("an input that fails", func(t *testing.T) {
		onlySkipped := writeDir(t, map[string]string{"kustomization.yaml": "resources: []\n"})

		inputs, stderr, err := read(t, &globalOptions{}, "", onlySkipped)

		require.ErrorContains(t, err, "no Kubernetes objects found under "+onlySkipped)
		assert.Nil(t, inputs)
		assert.Contains(t, stderr, "warning: ", "the notices explain the error")
	})

	t.Run("a config that fails", func(t *testing.T) {
		global := &globalOptions{config: filepath.Join(t.TempDir(), "absent")}

		_, _, err := read(t, global, "", skipping)

		require.ErrorContains(t, err, "config file")
	})
}

// The inputs of several paths are one, in the order of the arguments.
func TestInputOptions_ReadAll(t *testing.T) {
	object := func(name string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + "}\n"
	}
	dir := writeDir(t, map[string]string{
		"b.yaml": object("b"), "a.yaml": object("a"), "values.yaml": valuesYAML, "empty.yaml": "# none\n",
	})
	file := func(name string) string { return filepath.Join(dir, name) }

	// read runs the helper for paths, with stdin as given.
	read := func(t *testing.T, stdin string, paths ...string) (*input, string, error) {
		t.Helper()
		isolate(t)
		var stderr strings.Builder
		cmd := &cobra.Command{}
		cmd.SetContext(t.Context())
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetErr(&stderr)
		in, err := (&inputOptions{}).readAll(cmd, &globalOptions{}, paths)
		return in, stderr.String(), err
	}
	names := func(in *input) []string {
		var names []string
		for _, obj := range in.objs {
			names = append(names, obj.GetName())
		}
		return names
	}

	t.Run("objects, notices and title", func(t *testing.T) {
		in, stderr, err := read(t, object("in"), file("b.yaml"), file("values.yaml"), "-", file("empty.yaml"), file("a.yaml"))

		require.NoError(t, err)
		assert.Equal(t, []string{"b", "in", "a"}, names(in))
		assert.Equal(t, []string{
			file("values.yaml") + ": document 1: missing kind",
			file("empty.yaml") + ": no Kubernetes objects",
		}, in.notices)
		assert.Equal(t, "warning: "+strings.Join(in.notices, "\nwarning: ")+"\n", stderr)
		assert.Equal(t, "b.yaml and 4 more", in.title)
		assert.Equal(t, "default", in.defaultNamespace)
	})

	t.Run("one path keeps its title", func(t *testing.T) {
		in, _, err := read(t, "", file("b.yaml"))

		require.NoError(t, err)
		assert.Equal(t, "b.yaml", in.title)
	})

	t.Run("no path is stdin", func(t *testing.T) {
		in, _, err := read(t, object("in"))

		require.NoError(t, err)
		assert.Equal(t, "stdin", in.title)
		assert.Equal(t, []string{"in"}, names(in))
	})

	t.Run("no object in any", func(t *testing.T) {
		in, _, err := read(t, "", file("empty.yaml"), file("values.yaml"))

		require.EqualError(t, err, "no Kubernetes objects in any input")
		assert.Nil(t, in)
	})
}

// sourceLines are the file and line of each object of in, in their order.
func sourceLines(t *testing.T, in *input) []string {
	t.Helper()
	require.Len(t, in.sources, len(in.objs))
	var found []string
	for _, obj := range in.objs {
		source, known := in.sources[obj]
		require.True(t, known)
		found = append(found, fmt.Sprintf("%s %s:%d %s", obj.GetName(), source.File, source.Line, source.Template))
	}
	return found
}

func TestInput_Sources(t *testing.T) {
	object := func(name string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + "}\n"
	}
	dir := writeDir(t, map[string]string{
		"a.yaml": "# c\n" + object("a") + "---\n# Source: c/b.yaml\n" + object("b"),
		"c.yaml": object("c"),
	})
	a, c := filepath.Join(dir, "a.yaml"), filepath.Join(dir, "c.yaml")
	ofA := []string{"a " + a + ":2 ", "b " + a + ":7 c/b.yaml"}
	ofC := "c " + c + ":1 "

	// read runs readAll for paths, with stdin as given.
	read := func(t *testing.T, stdin string, paths ...string) *input {
		t.Helper()
		isolate(t)
		cmd := &cobra.Command{}
		cmd.SetContext(t.Context())
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetErr(io.Discard)
		in, err := (&inputOptions{}).readAll(cmd, &globalOptions{}, paths)
		require.NoError(t, err)
		return in
	}

	tests := []struct {
		name  string
		stdin string
		paths []string
		want  []string
	}{
		{name: "a file", paths: []string{a}, want: ofA},
		{name: "a folder", paths: []string{dir}, want: append(slices.Clone(ofA), ofC)},
		{name: "stdin has no file", stdin: "\n" + object("in"), want: []string{"in :2 "}},
		{name: "stdin by name", stdin: object("in"), paths: []string{"-"}, want: []string{"in :1 "}},
		{name: "several paths", stdin: object("in"), paths: []string{c, "-", a},
			want: append([]string{ofC, "in :1 "}, ofA...)},
		{name: "one file twice", paths: []string{c, c}, want: []string{ofC, ofC}},
		{name: "a folder and a file of it", paths: []string{dir, c}, want: append(slices.Clone(ofA), ofC, ofC)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sourceLines(t, read(t, tt.stdin, tt.paths...)))
		})
	}

	t.Run("the path as given", func(t *testing.T) {
		t.Chdir(dir)

		in := loadInput(t, config{}, "", "./c.yaml")

		assert.Equal(t, []string{"c ./c.yaml:1 "}, sourceLines(t, in))
	})

	t.Run("a cluster has none", func(t *testing.T) {
		isolate(t)
		serveCluster(t, func(string) int { return 200 })

		in := loadInput(t, config{}, "", "", "--cluster")

		assert.NotEmpty(t, in.objs)
		assert.Empty(t, in.sources)
	})
}

func TestInputOptions_Flags(t *testing.T) {
	cluster := []string{"cluster", "all-namespaces", "context"}
	object := []string{"namespace", "exclude"}

	all := &cobra.Command{}
	(&inputOptions{}).addFlags(all)
	for _, name := range append(cluster, object...) {
		assert.NotNil(t, all.Flags().Lookup(name), name)
	}

	alone := &cobra.Command{}
	(&inputOptions{}).addObjectFlags(alone, "help for n")
	for _, name := range object {
		assert.NotNil(t, alone.Flags().Lookup(name), name)
	}
	for _, name := range cluster {
		assert.Nil(t, alone.Flags().Lookup(name), name)
	}
	assert.Equal(t, "help for n", alone.Flags().Lookup("namespace").Usage)
}

// The parser names a folder and this package a file, both in the same way.
func TestAnalyzeCommand_UnprintablePath_FolderAndFileAlike(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows takes no such names")
	}
	const (
		name  = "a\n\"b\" \\c"
		shown = `a\n"b" \c`
	)
	tests := []struct {
		name, message string
		create        func(path string) error
	}{
		{
			name:    "a folder without objects",
			message: "no Kubernetes objects found under ",
			create:  func(path string) error { return os.Mkdir(path, 0o700) },
		},
		{
			name:    "a file without objects",
			message: "no Kubernetes objects in ",
			create:  func(path string) error { return os.WriteFile(path, []byte("# none\n"), 0o600) },
		},
		{name: "a path that is not there", message: "failed to read input file: stat "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			if tt.create != nil {
				require.NoError(t, tt.create(path))
			}

			code, stdout, stderr := run(t, "", "analyze", path)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, tt.message+dir+string(filepath.Separator)+shown)
		})
	}
}

func TestWithoutPath(t *testing.T) {
	pathErr := &fs.PathError{Op: "open", Path: "gone", Err: fs.ErrNotExist}
	other := errors.New("open gone: no such thing")
	tests := []struct {
		name      string
		err, want error
	}{
		{name: "a PathError", err: pathErr, want: fs.ErrNotExist},
		{name: "a wrapped PathError", err: fmt.Errorf("read: %w", pathErr), want: fs.ErrNotExist},
		{name: "any other error", err: other, want: other},
		{name: "no error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, withoutPath(tt.err))
		})
	}
}

// A kubeconfig can be a pipe, as with KUBECONFIG=<(...), which gives its content
// once: a second read finds nothing, or waits for a writer that does not come.
func TestMain_KubeconfigIsReadOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no /dev/fd and no named pipes")
	}
	// cluster returns a kubeconfig for a server that has one Pod called name,
	// which reads a ConfigMap, and the count of the requests to it.
	cluster := func(t *testing.T, name string) (string, *atomic.Int32) {
		t.Helper()
		requests := new(atomic.Int32)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			items := ""
			switch filepath.Base(r.URL.Path) {
			case "pods":
				items = fmt.Sprintf(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":%q,"namespace":"default"},`+
					`"spec":{"containers":[{"name":"c","envFrom":[{"configMapRef":{"name":"settings"}}]}]}}`, name)
			case "configmaps":
				items = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"settings","namespace":"default"}}`
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"List","items":[%s]}`, items)
		}))
		t.Cleanup(server.Close)
		return writeKubeconfig(t, server.URL), requests
	}
	// pipes each return the path of a pipe that gives content once.
	pipes := []struct {
		name string
		make func(t *testing.T, content []byte) string
	}{
		{name: "an open pipe", make: func(t *testing.T, content []byte) string {
			t.Helper()
			reader, writer, err := os.Pipe()
			require.NoError(t, err)
			t.Cleanup(func() { _ = reader.Close() })
			_, err = writer.Write(content)
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			return fmt.Sprintf("/dev/fd/%d", reader.Fd())
		}},
		{name: "a named pipe", make: func(t *testing.T, content []byte) string {
			t.Helper()
			path := filepath.Join(t.TempDir(), "kubeconfig")
			mkfifo(t, path)
			go func() { _ = os.WriteFile(path, content, 0o600) }()
			return path
		}},
	}
	// places each make the run read pipe, and return the flags that do so.
	places := []struct {
		name  string
		place func(t *testing.T, pipe string) []string
		// behind adds a second file of $KUBECONFIG, for another cluster.
		behind bool
	}{
		{name: "$KUBECONFIG", place: func(t *testing.T, pipe string) []string {
			t.Helper()
			t.Setenv("KUBECONFIG", pipe)
			return nil
		}},
		{name: "cluster.kubeconfig", place: func(t *testing.T, pipe string) []string {
			t.Helper()
			given := filepath.Join(t.TempDir(), "given.yaml")
			writeFile(t, given, fmt.Sprintf("cluster: {kubeconfig: %q}\n", pipe))
			return []string{"--config", given}
		}},
		{name: "$KUBECONFIG in front of a file", behind: true},
	}
	// start makes the clusters and returns the flags of a run that reads the
	// kubeconfig of the first from a pipe.
	type run struct {
		flags        []string
		file         string // behind the pipe, or empty
		used, unused *atomic.Int32
	}
	start := func(t *testing.T, pipe func(*testing.T, []byte) string,
		place func(*testing.T, string) []string, behind bool,
	) run {
		t.Helper()
		isolate(t)
		first, used := cluster(t, "of-the-pipe")
		content, err := os.ReadFile(first)
		require.NoError(t, err)
		path := pipe(t, content)
		if !behind {
			return run{flags: place(t, path), used: used}
		}
		file, unused := cluster(t, "of-the-file")
		t.Setenv("KUBECONFIG", path+string(filepath.ListSeparator)+file)
		return run{file: file, used: used, unused: unused}
	}

	for _, p := range pipes {
		for _, pl := range places {
			for _, command := range []string{"analyze", "check"} {
				for _, over := range []bool{false, true} {
					name := command + " " + p.name + " as " + pl.name
					if over {
						name += " with --out over a report"
					}
					t.Run(name, func(t *testing.T) {
						r := start(t, p.make, pl.place, pl.behind)
						args := append([]string{command, "--cluster", "-o", "json"}, r.flags...)
						out := ""
						// Only an --out with content makes the run look at
						// what it read.
						if over {
							out = tempFile(t, "report-*.json", "left from an earlier run")
							args = append(args, "--out", out)
						}

						var (
							code           int
							stdout, stderr string
						)
						finishes(t, func() { code, stdout, stderr = call("", args...) })

						require.Equal(t, exitOK, code, stderr)
						assert.Positive(t, r.used.Load(), "the cluster of the pipe was not read")
						if r.unused != nil {
							assert.Zero(t, r.unused.Load(), "the cluster of the file behind the pipe was read")
						}
						report := []byte(stdout)
						if over {
							var err error
							report, err = os.ReadFile(out)
							require.NoError(t, err)
						}
						assert.Contains(t, string(report), `"schemaVersion"`)
						if command == "analyze" {
							assert.Contains(t, string(report), "of-the-pipe")
							assert.NotContains(t, string(report), "of-the-file")
						}
					})
				}
			}
		}

		t.Run(p.name+" in front of a file that is --out", func(t *testing.T) {
			r := start(t, p.make, nil, true)
			content, err := os.ReadFile(r.file)
			require.NoError(t, err)

			var (
				code           int
				stdout, stderr string
			)
			finishes(t, func() { code, stdout, stderr = call("", "check", "--cluster", "--out", r.file) })

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, refusedOut(r.file))
			assertContent(t, r.file, string(content))
		})
	}
}
