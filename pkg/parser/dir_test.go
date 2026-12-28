package parser_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	kustomizeSkip = "files are read as written; for the built result run kustomize build"
	irregularSkip = "not a regular file"
	helmHint      = "; if this is a Helm template, render the chart first: helm template <chart> | cartographer analyze -"
	valuesYAML    = "replicaCount: 2\nimage:\n  repository: nginx\n"
)

func configMap(name string) string {
	return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n"
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	require.NoError(t, os.Symlink(target, link))
}

func mkfifo(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no FIFO files")
	}
	out, err := exec.CommandContext(t.Context(), "mkfifo", path).CombinedOutput()
	require.NoError(t, err, string(out))
}

// finishes ends the run when read does not return soon. It panics, because only
// the end of the process stops a read of a device, which takes more memory all
// the time.
func finishes(t *testing.T, read func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		read()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		panic(t.Name() + ": the read did not return")
	}
}

func objectNames(objs []*unstructured.Unstructured) []string {
	var names []string
	for _, o := range objs {
		names = append(names, o.GetName())
	}
	return names
}

func under(dir string, skipped ...parser.Skipped) []parser.Skipped {
	var out []parser.Skipped
	for _, s := range skipped {
		out = append(out, parser.Skipped{Path: filepath.Join(dir, s.Path), Reason: s.Reason})
	}
	return out
}

func TestParseDir(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string
		want    []string
		skipped []parser.Skipped
	}{
		{
			name: "nested directories in lexical order",
			files: map[string]string{
				"z.yaml":     configMap("z"),
				"b/c/d.yaml": configMap("bcd"),
				"b/a.yaml":   configMap("ba"),
				"a.yaml":     configMap("a"),
				"c.yaml":     configMap("c"),
			},
			want: []string{"a", "ba", "bcd", "c", "z"},
		},
		{
			name: "json, yml and upper-case extensions",
			files: map[string]string{
				"a.json": `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"json"}}`,
				"b.yml":  configMap("yml"),
				"c.YAML": configMap("upper"),
				"d.Json": `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"mixed"}}`,
			},
			want: []string{"json", "yml", "upper", "mixed"},
		},
		{
			name: "multi-document file, List and generateName",
			files: map[string]string{
				"a.yaml": configMap("one") + "---\n" + configMap("two"),
				"b.yaml": "apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: Pod\n  metadata:\n    name: item\n",
				"c.yaml": "apiVersion: batch/v1\nkind: Job\nmetadata:\n  generateName: gen-\n",
			},
			want: []string{"one", "two", "item", "gen-*"},
		},
		{
			name: "values.yaml beside a manifest",
			files: map[string]string{
				"cm.yaml":     configMap("cm"),
				"values.yaml": valuesYAML,
			},
			want:    []string{"cm"},
			skipped: []parser.Skipped{{Path: "values.yaml", Reason: "document 1: missing kind"}},
		},
		{
			name: "documents that are not objects",
			files: map[string]string{
				"a.yaml": "- one\n- two\n---\njust text\n---\n" + configMap("kept") + "---\n42\n",
				"b.yaml": "kind: Deployment\nmetadata:\n  name: a\n",
				"c.yaml": "apiVersion: kind.x-k8s.io/v1alpha4\nkind: Cluster\n",
				"d.yaml": "apiVersion: v1\n",
				"e.json": `[{"name":"a"}]`,
				"f.json": `{"name":"pkg","version":"1.0.0"}`,
				"g.yaml": "kind: List\nitems: []\n",
			},
			want: []string{"kept"},
			skipped: []parser.Skipped{
				{Path: "a.yaml", Reason: "document 1: expected a mapping, got a list"},
				{Path: "a.yaml", Reason: "document 2: expected a mapping, got a single value"},
				{Path: "a.yaml", Reason: "document 4: expected a mapping, got a single value"},
				{Path: "b.yaml", Reason: "document 1: Deployment is missing apiVersion"},
				{Path: "c.yaml", Reason: "document 1: Cluster is missing metadata.name"},
				{Path: "d.yaml", Reason: "document 1: missing kind"},
				{Path: "e.json", Reason: "document 1: expected a mapping, got a list"},
				{Path: "f.json", Reason: "document 1: missing kind"},
				{Path: "g.yaml", Reason: "document 1: List is missing apiVersion"},
			},
		},
		{
			// A list's entries are not mapping keys, so repeats lose nothing.
			name: "list that repeats the words kind and metadata",
			files: map[string]string{
				"a.yaml": configMap("a"),
				"b.yaml": "- kind\n- x\n- kind\n- metadata\n- y\n- metadata\n",
			},
			want:    []string{"a"},
			skipped: []parser.Skipped{{Path: "b.yaml", Reason: "document 1: expected a mapping, got a list"}},
		},
		{
			name: "empty documents and files are not recorded",
			files: map[string]string{
				"a.yaml": "---\n# comment\n---\n{}\n---\n" + configMap("a"),
				"b.yaml": "",
				"c.yaml": "# only a comment\n",
			},
			want: []string{"a"},
		},
		{
			name: "dot files and directories are not read",
			files: map[string]string{
				".hidden.yaml":        "invalid: [",
				".git/config.yaml":    "invalid: [",
				"sub/.cache/a.yaml":   "invalid: [",
				"sub/.a.yaml":         "invalid: [",
				"sub/b.yaml":          configMap("b"),
				".cartographer.yaml":  valuesYAML,
				"visible/.keep/c.yml": configMap("c"),
			},
			want: []string{"b"},
		},
		{
			name: "other files are ignored without a notice",
			files: map[string]string{
				"README.md":       "invalid: [",
				"Kustomization":   "invalid: [",
				"yaml":            "invalid: [",
				"a.yaml.bak":      "invalid: [",
				"dir.yaml/b.yaml": configMap("b"),
			},
			want: []string{"b"},
		},
		{
			name: "kustomization files at any depth are not parsed",
			files: map[string]string{
				"a.yaml":                     configMap("a"),
				"kustomization.yaml":         "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\n",
				"overlay/kustomization.yml":  "invalid: [",
				"overlay/kustomization.json": `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"json"}}`,
			},
			want: []string{"a", "json"},
			skipped: []parser.Skipped{
				{Path: "kustomization.yaml", Reason: kustomizeSkip},
				{Path: "overlay/kustomization.yml", Reason: kustomizeSkip},
			},
		},
		{
			name: "Chart.yaml below the root is not the chart error",
			files: map[string]string{
				"a.yaml":            configMap("a"),
				"charts/Chart.yaml": "apiVersion: v2\nname: sub\n",
			},
			want:    []string{"a"},
			skipped: []parser.Skipped{{Path: "charts/Chart.yaml", Reason: "document 1: missing kind"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, tt.files)

			objs, skipped, _, err := parser.ParseDir(dir)

			require.NoError(t, err)
			assert.Equal(t, tt.want, objectNames(objs))
			assert.Equal(t, under(dir, tt.skipped...), skipped)
		})
	}
}

func TestParseDir_RelativeRoot(t *testing.T) {
	tests := []struct {
		name, workdir, dir, skipped string
	}{
		{name: "dot", workdir: ".", dir: ".", skipped: "values.yaml"},
		{name: "dot dot", workdir: "sub", dir: "..", skipped: "../values.yaml"},
		{name: "trailing separator", workdir: ".", dir: "./", skipped: "values.yaml"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"sub/a.yaml": configMap("a"), "values.yaml": valuesYAML})
			t.Chdir(filepath.Join(dir, tt.workdir))

			objs, skipped, _, err := parser.ParseDir(tt.dir)

			require.NoError(t, err)
			assert.Equal(t, []string{"a"}, objectNames(objs))
			assert.Equal(t, []parser.Skipped{{Path: tt.skipped, Reason: "document 1: missing kind"}}, skipped)
		})
	}
}

func TestParseDir_Symlinks(t *testing.T) {
	t.Run("root is a symlink and paths are reported through it", func(t *testing.T) {
		target, parent := t.TempDir(), t.TempDir()
		writeFiles(t, target, map[string]string{"a.yaml": configMap("a"), "values.yaml": valuesYAML})
		link := filepath.Join(parent, "link")
		symlink(t, target, link)

		objs, skipped, _, err := parser.ParseDir(link)

		require.NoError(t, err)
		assert.Equal(t, []string{"a"}, objectNames(objs))
		assert.Equal(t, under(link, parser.Skipped{Path: "values.yaml", Reason: "document 1: missing kind"}), skipped)
	})

	t.Run("file is read and directory is not entered", func(t *testing.T) {
		outside, dir := t.TempDir(), t.TempDir()
		writeFiles(t, outside, map[string]string{"file.yaml": configMap("linked"), "more/b.yaml": configMap("b")})
		writeFiles(t, dir, map[string]string{"z.yaml": configMap("z")})
		symlink(t, filepath.Join(outside, "file.yaml"), filepath.Join(dir, "a.yaml"))
		symlink(t, filepath.Join(outside, "more"), filepath.Join(dir, "more"))
		symlink(t, filepath.Join(outside, "file.yaml"), filepath.Join(dir, "notes.txt"))
		symlink(t, filepath.Join(outside, "gone"), filepath.Join(dir, "gone.txt"))
		symlink(t, filepath.Join(outside, "gone"), filepath.Join(dir, ".#z.yaml"))

		objs, skipped, _, err := parser.ParseDir(dir)

		require.NoError(t, err)
		assert.Equal(t, []string{"linked", "z"}, objectNames(objs))
		assert.Equal(t, under(dir, parser.Skipped{Path: "more", Reason: "symlink to a directory"}), skipped)
	})

	t.Run("broken symlink with a matching extension is an error", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"a.yaml": configMap("a")})
		symlink(t, filepath.Join(dir, "gone"), filepath.Join(dir, "b.yaml"))

		objs, skipped, _, err := parser.ParseDir(dir)

		require.ErrorIs(t, err, os.ErrNotExist)
		assert.Contains(t, err.Error(), filepath.Join(dir, "b.yaml")+": broken symlink")
		assert.Nil(t, objs)
		assert.Nil(t, skipped)
	})
}

// "link/.." is the parent of what link points at, so a name that drops the two
// is that of another file.
func TestParseDir_DotDotAfterALink(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"real/manifests/a.yaml":      configMap("read"),
		"real/manifests/values.yaml": valuesYAML,
		"manifests/a.yaml":           configMap("decoy"),
	})
	require.NoError(t, os.Mkdir(filepath.Join(root, "real", "sub"), 0o700))
	symlink(t, "real/sub", filepath.Join(root, "link"))
	symlink(t, "real", filepath.Join(root, "near"))

	tests := []struct {
		name string
		dir  string
		// named is the directory in the names of what was read there.
		named string
		want  string
	}{
		{name: "kept as written", dir: "link/../manifests", named: "link/../manifests", want: "read"},
		{name: "at the end of the path", dir: "link/..", named: "link/../manifests", want: "read"},
		{name: "with a trailing separator", dir: "link/../manifests/", named: "link/../manifests", want: "read"},
		{name: "in an absolute path", dir: root + "/link/../manifests", named: root + "/link/../manifests", want: "read"},
		{name: "cleaned after a directory", dir: "real/sub/../manifests", named: "real/manifests", want: "read"},
		{name: "cleaned after a link beside its target", dir: "near/../manifests/", named: "manifests", want: "decoy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(root)

			objs, skipped, sources, err := parser.ParseDir(tt.dir)

			require.NoError(t, err)
			require.Equal(t, []string{tt.want}, objectNames(objs))
			assert.Equal(t, tt.named+"/a.yaml", sources[objs[0]].File)
			data, err := os.ReadFile(sources[objs[0]].File)
			require.NoError(t, err)
			assert.Equal(t, configMap(tt.want), string(data))
			if tt.want == "read" {
				require.Len(t, skipped, 1)
				assert.Equal(t, tt.named+"/values.yaml", skipped[0].Path)
			}
		})
	}
}

func TestCleanPath(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"real/manifests/a.yaml": configMap("read"),
		"real/only.yaml":        configMap("only"),
		"manifests/a.yaml":      configMap("decoy"),
	})
	require.NoError(t, os.Mkdir(filepath.Join(root, "real", "sub"), 0o700))
	symlink(t, "real/sub", filepath.Join(root, "link"))

	tests := []struct{ name, path, want string }{
		{name: "nothing to clean", path: "manifests/a.yaml", want: "manifests/a.yaml"},
		{name: "a file that is there", path: "./real//sub/../manifests/a.yaml", want: "real/manifests/a.yaml"},
		{name: "a file that is not there", path: "./gone//base/../a.yaml", want: "gone/a.yaml"},
		{name: "another file once cleaned", path: "link/../manifests/a.yaml", want: "link/../manifests/a.yaml"},
		{name: "another directory once cleaned", path: "./link/..", want: "./link/.."},
		{name: "no file once cleaned", path: "link/../only.yaml", want: "link/../only.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(root)

			assert.Equal(t, filepath.FromSlash(tt.want), filepath.FromSlash(parser.CleanPath(tt.path)))
		})
	}
}

func TestManifestFiles(t *testing.T) {
	t.Run("those that ParseDir reads, with or without an object", func(t *testing.T) {
		outside, dir := t.TempDir(), t.TempDir()
		writeFiles(t, outside, map[string]string{"file.yaml": configMap("linked"), "more/b.yaml": configMap("b")})
		writeFiles(t, dir, map[string]string{
			"a.yaml": configMap("a"), "empty.yaml": "", "kustomization.yaml": "resources: [a.yaml]\n",
			"sub/values.yml": valuesYAML, "report.json": "{}",
			"notes.txt": "x", ".hidden.yaml": valuesYAML, ".git/c.yaml": valuesYAML,
		})
		symlink(t, filepath.Join(outside, "file.yaml"), filepath.Join(dir, "link.yaml"))
		symlink(t, filepath.Join(outside, "more"), filepath.Join(dir, "more"))
		mkfifo(t, filepath.Join(dir, "pipe.yaml"))

		var (
			files []string
			err   error
		)
		finishes(t, func() { files, err = parser.ManifestFiles(dir) })

		require.NoError(t, err)
		var want []string
		for _, name := range []string{"a.yaml", "empty.yaml", "kustomization.yaml", "link.yaml", "report.json", "sub/values.yml"} {
			want = append(want, filepath.Join(dir, name))
		}
		assert.Equal(t, want, files)
	})

	t.Run("named as ParseDir names them", func(t *testing.T) {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"real/manifests/a.yaml": configMap("a")})
		require.NoError(t, os.Mkdir(filepath.Join(root, "real", "sub"), 0o700))
		symlink(t, "real/sub", filepath.Join(root, "link"))
		t.Chdir(root)

		files, err := parser.ManifestFiles("link/../manifests")

		require.NoError(t, err)
		assert.Equal(t, []string{"link/../manifests/a.yaml"}, files)
	})

	t.Run("a directory that ParseDir refuses", func(t *testing.T) {
		for name, dir := range map[string]string{"absent": filepath.Join(t.TempDir(), "absent"), "a chart": t.TempDir()} {
			t.Run(name, func(t *testing.T) {
				if name == "a chart" {
					writeFiles(t, dir, map[string]string{"Chart.yaml": "name: c\n"})
				}

				files, err := parser.ManifestFiles(dir)

				require.Error(t, err)
				assert.Empty(t, files)
			})
		}
	})
}

// Reading a pipe or a device may never end.
func TestParseDir_NotARegularFile(t *testing.T) {
	skippedEntry := []parser.Skipped{{Path: "b.yaml", Reason: irregularSkip}}

	tests := []struct {
		name string
		// setup adds an entry to dir, which holds the ConfigMap "a".
		setup   func(t *testing.T, dir string)
		want    []string
		skipped []parser.Skipped
	}{
		{
			name: "a FIFO",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				mkfifo(t, filepath.Join(dir, "b.yaml"))
			},
			want: []string{"a"}, skipped: skippedEntry,
		},
		{
			name: "a link to a FIFO",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				pipe := filepath.Join(t.TempDir(), "pipe")
				mkfifo(t, pipe)
				symlink(t, pipe, filepath.Join(dir, "b.yaml"))
			},
			want: []string{"a"}, skipped: skippedEntry,
		},
		{
			name: "a link to a device",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				if runtime.GOOS == "windows" {
					t.Skip("Windows has no /dev/zero")
				}
				symlink(t, "/dev/zero", filepath.Join(dir, "b.yaml"))
			},
			want: []string{"a"}, skipped: skippedEntry,
		},
		{
			name: "a link to a regular file is read",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				outside := t.TempDir()
				writeFiles(t, outside, map[string]string{"b.yaml": configMap("linked")})
				symlink(t, filepath.Join(outside, "b.yaml"), filepath.Join(dir, "b.yaml"))
			},
			want: []string{"a", "linked"},
		},
		{
			name: "a FIFO with another extension is ignored",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				mkfifo(t, filepath.Join(dir, "b.txt"))
			},
			want: []string{"a"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"a.yaml": configMap("a")})
			tt.setup(t, dir)

			var (
				objs    []*unstructured.Unstructured
				skipped []parser.Skipped
				err     error
			)
			finishes(t, func() { objs, skipped, _, err = parser.ParseDir(dir) })

			require.NoError(t, err)
			assert.Equal(t, tt.want, objectNames(objs))
			assert.Equal(t, under(dir, tt.skipped...), skipped)
		})
	}
}

// A path that the caller names is read whatever it is, such as /dev/stdin.
func TestParseFile_Pipe(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	mkfifo(t, pipe)

	var (
		objs              []*unstructured.Unstructured
		writeErr, readErr error
	)
	finishes(t, func() {
		written := make(chan error)
		go func() { written <- os.WriteFile(pipe, []byte(configMap("piped")), 0o600) }()
		objs, _, _, readErr = parser.ParseFile(pipe)
		writeErr = <-written
	})

	require.NoError(t, writeErr)
	require.NoError(t, readErr)
	assert.Equal(t, []string{"piped"}, objectNames(objs))
}

func TestParseDir_FileErrors(t *testing.T) {
	tests := []struct {
		name    string
		content string
		hint    bool
	}{
		{name: "invalid YAML", content: "kind: [\n"},
		{name: "invalid JSON", content: `{"kind": ]`},
		{name: "template expression", content: "metadata:\n  name: {{ .Release.Name }}\n", hint: true},
		{name: "template action first", content: "{{- if .Values.on }}\n" + configMap("a") + "{{- end }}\n", hint: true},
		{name: "bad List item", content: "apiVersion: v1\nkind: List\nitems:\n- kind: Pod\n"},
		{name: "scalar List item with braces", content: "apiVersion: v1\nkind: List\nitems:\n- '{{ x }}'\n"},
		{name: "List items not a list", content: "apiVersion: v1\nkind: List\nitems: nope\n"},
		{name: "object lost to a missing separator", content: configMap("a") + configMap("b")},
		{name: "object lost after a skipped document", content: "kind: a\n...\n" + configMap("b")},
		{name: "repeated key in a document that is not an object", content: "metadata: a\nmetadata: b\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			// values.yaml is skipped before the error, which must still drop the entry.
			writeFiles(t, dir, map[string]string{"a.yaml": configMap("fine"), "b/values.yaml": valuesYAML, "sub/bad.yaml": tt.content})

			objs, skipped, _, err := parser.ParseDir(dir)

			require.Error(t, err)
			assert.Nil(t, objs)
			assert.Nil(t, skipped)
			assert.Contains(t, err.Error(), filepath.Join(dir, "sub", "bad.yaml")+": document ")
			if tt.hint {
				assert.Contains(t, err.Error(), helmHint)
			} else {
				assert.NotContains(t, err.Error(), "helm template")
			}
		})
	}
}

func TestParseDir_ListItemErrorMatchesParseYAML(t *testing.T) {
	content := configMap("a") + "---\napiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: Pod\n"
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"a.yaml": content})

	_, _, want := parser.ParseYAML([]byte(content))
	require.EqualError(t, want, "document 2: List item 1: Pod is missing metadata.name")
	_, _, _, err := parser.ParseDir(dir)

	assert.EqualError(t, err, filepath.Join(dir, "a.yaml")+": "+want.Error())
}

func TestParseDir_NoObjects(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string
		skipped []parser.Skipped
	}{
		{name: "empty directory"},
		{
			name:    "only documents to skip",
			files:   map[string]string{"values.yaml": valuesYAML},
			skipped: []parser.Skipped{{Path: "values.yaml", Reason: "document 1: missing kind"}},
		},
		{name: "only ignored files", files: map[string]string{"README.md": "# hi", ".a.yaml": configMap("a")}},
		{name: "only an empty List", files: map[string]string{"a.yaml": "apiVersion: v1\nkind: List\nitems: []\n"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, tt.files)

			objs, skipped, _, err := parser.ParseDir(dir)

			require.EqualError(t, err, "no Kubernetes objects found under "+dir)
			assert.Nil(t, objs)
			assert.Equal(t, under(dir, tt.skipped...), skipped)
		})
	}
}

func TestParseFile(t *testing.T) {
	tests := []struct {
		name, file, content string
		want                []string
		skipped             string
	}{
		{name: "objects", file: "a.yaml", content: configMap("a") + "---\n" + configMap("b"), want: []string{"a", "b"}},
		{name: "any extension", file: "a.txt", content: configMap("a"), want: []string{"a"}},
		{name: "a dot file", file: ".a.yaml", content: configMap("a"), want: []string{"a"}},
		{
			name: "a document that is not an object", file: "a.yaml", content: valuesYAML + "---\n" + configMap("kept"),
			want: []string{"kept"}, skipped: "document 1: missing kind",
		},
		{name: "kustomization.yaml", file: "kustomization.yaml", content: configMap("a"), skipped: kustomizeSkip},
		{name: "kustomization.yml", file: "kustomization.yml", content: "invalid: [", skipped: kustomizeSkip},
		{name: "comments only", file: "a.yaml", content: "# nothing\n"},
		{name: "empty", file: "a.yaml", content: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{tt.file: tt.content})
			path := filepath.Join(dir, tt.file)

			objs, skipped, _, err := parser.ParseFile(path)

			require.NoError(t, err)
			assert.Equal(t, tt.want, objectNames(objs))
			var want []parser.Skipped
			if tt.skipped != "" {
				want = []parser.Skipped{{Path: path, Reason: tt.skipped}}
			}
			assert.Equal(t, want, skipped)
		})
	}
}

func TestParseFile_Errors(t *testing.T) {
	tests := []struct {
		name, content string
		hint          bool
	}{
		{name: "invalid YAML", content: "kind: [\n"},
		{name: "template", content: "metadata:\n  name: {{ .Release.Name }}\n", hint: true},
		{name: "object lost to a missing separator", content: configMap("a") + configMap("b")},
		{name: "bad List item", content: "apiVersion: v1\nkind: List\nitems:\n- kind: Pod\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"a.yaml": tt.content})
			path := filepath.Join(dir, "a.yaml")

			objs, skipped, _, err := parser.ParseFile(path)

			require.Error(t, err)
			assert.Contains(t, err.Error(), path+": document ")
			assert.Equal(t, tt.hint, strings.Contains(err.Error(), helmHint))
			assert.Nil(t, objs)
			assert.Nil(t, skipped)
		})
	}

	t.Run("absent", func(t *testing.T) {
		_, _, _, err := parser.ParseFile(filepath.Join(t.TempDir(), "absent.yaml"))

		require.ErrorIs(t, err, os.ErrNotExist)
	})
}

func TestParseDir_HelmChart(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"Chart.yaml":        "apiVersion: v2\nname: c\n",
		"AAA.yaml":          "invalid: [",
		"templates/cm.yaml": "{{ .Values.x }}",
	})
	link := filepath.Join(t.TempDir(), "link")
	symlink(t, dir, link)

	for _, path := range []string{dir, link} {
		_, _, _, err := parser.ParseDir(path)

		assert.EqualError(t, err, path+" is a Helm chart; render it first: helm template "+path+" | cartographer analyze -")
	}
}

func TestParseDir_NotADirectory(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"a.yaml": configMap("a")})
	symlink(t, filepath.Join(dir, "a.yaml"), filepath.Join(dir, "link"))

	for name, path := range map[string]string{
		"file":            filepath.Join(dir, "a.yaml"),
		"symlink to file": filepath.Join(dir, "link"),
		"missing path":    filepath.Join(dir, "nope"),
		"empty path":      "",
	} {
		t.Run(name, func(t *testing.T) {
			objs, skipped, _, err := parser.ParseDir(path)

			require.Error(t, err)
			assert.Contains(t, err.Error(), path)
			assert.Nil(t, objs)
			assert.Nil(t, skipped)
		})
	}
}

func TestParseDir_Unreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	for name, path := range map[string]string{"file": "sub/a.yaml", "directory": "sub"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"b.yaml": configMap("b"), "sub/a.yaml": configMap("a")})
			locked := filepath.Join(dir, path)
			require.NoError(t, os.Chmod(locked, 0))
			t.Cleanup(func() { assert.NoError(t, os.Chmod(locked, 0o700)) })

			_, _, _, err := parser.ParseDir(dir)

			require.ErrorIs(t, err, os.ErrPermission)
			assert.Contains(t, err.Error(), path)
		})
	}
}

// A line break in a file name must not split the message that names the file.
func TestParse_PathsInErrorsStayOnOneLine(t *testing.T) {
	const name = "a\nb\x1bc"
	parseDir := func(path string) error {
		_, _, _, err := parser.ParseDir(path)
		return err
	}
	parseFile := func(path string) error {
		_, _, _, err := parser.ParseFile(path)
		return err
	}
	lock := func(t *testing.T, path string) {
		t.Helper()
		if os.Geteuid() == 0 {
			t.Skip("root reads everything")
		}
		require.NoError(t, os.Chmod(path, 0))
		t.Cleanup(func() { assert.NoError(t, os.Chmod(path, 0o700)) })
	}

	tests := []struct {
		name string
		// setup makes what is read below dir and returns its path.
		setup func(t *testing.T, dir string) string
		parse func(path string) error
		want  string
		cause error
	}{
		{
			name:  "a directory that is not there",
			setup: func(_ *testing.T, dir string) string { return filepath.Join(dir, name) },
			parse: parseDir, want: "open ", cause: os.ErrNotExist,
		},
		{
			name: "a directory without objects",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o700))
				return filepath.Join(dir, name)
			},
			parse: parseDir, want: "no Kubernetes objects found under ",
		},
		{
			name: "a Helm chart",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				writeFiles(t, dir, map[string]string{name + "/Chart.yaml": "name: c\n"})
				return filepath.Join(dir, name)
			},
			parse: parseDir, want: " is a Helm chart",
		},
		{
			name: "a broken symlink",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				symlink(t, filepath.Join(dir, "gone"), filepath.Join(dir, name+".yaml"))
				return dir
			},
			parse: parseDir, want: ": broken symlink: stat ", cause: os.ErrNotExist,
		},
		{
			name: "a file in a directory that does not parse",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				writeFiles(t, dir, map[string]string{name + ".yaml": "kind: [\n"})
				return dir
			},
			parse: parseDir, want: ": document 1: ",
		},
		{
			name: "a file that does not parse",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				writeFiles(t, dir, map[string]string{name + ".yaml": "kind: [\n"})
				return filepath.Join(dir, name+".yaml")
			},
			parse: parseFile, want: ": document 1: ",
		},
		{
			name:  "a file that is not there",
			setup: func(_ *testing.T, dir string) string { return filepath.Join(dir, name) },
			parse: parseFile, want: "open ", cause: os.ErrNotExist,
		},
		{
			name: "an unreadable file in a directory",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				writeFiles(t, dir, map[string]string{name + ".yaml": configMap("a")})
				lock(t, filepath.Join(dir, name+".yaml"))
				return dir
			},
			parse: parseDir, want: "open ", cause: os.ErrPermission,
		},
		{
			name: "an unreadable subdirectory",
			setup: func(t *testing.T, dir string) string {
				t.Helper()
				require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o700))
				lock(t, filepath.Join(dir, name))
				return dir
			},
			parse: parseDir, want: "open ", cause: os.ErrPermission,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.parse(tt.setup(t, t.TempDir()))

			require.ErrorContains(t, err, tt.want)
			assert.Contains(t, err.Error(), `a\nb\x1bc`)
			assert.NotContains(t, err.Error(), "\n")
			assert.NotContains(t, err.Error(), "\x1b")
			if tt.cause != nil {
				assert.ErrorIs(t, err, tt.cause)
			}
		})
	}
}

// A folder and a file of one name are named alike: a quote and a backslash are
// left as they are, also next to a rune that is escaped.
func TestParse_FolderAndFileAreNamedAlike(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows takes no such names")
	}
	const (
		name  = "a\n\"b\" \\c"
		shown = `a\n"b" \c`
	)
	parseDir := func(path string) error {
		_, _, _, err := parser.ParseDir(path)
		return err
	}
	parseFile := func(path string) error {
		_, _, _, err := parser.ParseFile(path)
		return err
	}

	tests := []struct {
		name  string
		setup func(t *testing.T, path string)
		parse func(path string) error
	}{
		{
			name: "a directory without objects",
			setup: func(t *testing.T, path string) {
				t.Helper()
				require.NoError(t, os.Mkdir(path, 0o700))
			},
			parse: parseDir,
		},
		{name: "a directory that is not there", parse: parseDir},
		{
			name: "a file that does not parse",
			setup: func(t *testing.T, path string) {
				t.Helper()
				require.NoError(t, os.WriteFile(path, []byte("kind: [\n"), 0o600))
			},
			parse: parseFile,
		},
		{name: "a file that is not there", parse: parseFile},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			if tt.setup != nil {
				tt.setup(t, path)
			}

			err := tt.parse(path)

			assert.ErrorContains(t, err, dir+string(filepath.Separator)+shown)
		})
	}
}

// What the GitHub runner reads as a command is escaped in a path too.
func TestParseFile_RunnerCommandInPathIsEscaped(t *testing.T) {
	tests := []struct {
		name, path, shown string
	}{
		{name: "old command", path: "##[error]x.yaml", shown: `##\x5berror]x.yaml`},
		{name: "command at the start", path: "::error::x.yaml", shown: `\x3a:error::x.yaml`},
		{name: "colons inside", path: "a::b.yaml", shown: "a::b.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())

			_, _, _, err := parser.ParseFile(tt.path)

			require.ErrorIs(t, err, os.ErrNotExist)
			assert.ErrorContains(t, err, "open "+tt.shown+": ")
		})
	}
}

// Only a path that would break up the message is escaped.
func TestParseFile_PrintablePathIsNotEscaped(t *testing.T) {
	path := filepath.Join(t.TempDir(), `a "b" \c é.yaml`)

	_, _, _, err := parser.ParseFile(path)

	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Contains(t, err.Error(), "open "+path+": ")
}
