package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// pathsAppYAML refers to two objects that pathsBaseYAML declares.
	pathsAppYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec:
  template:
    metadata: {labels: {app: web}}
    spec:
      containers:
        - name: c
          image: i:1
          envFrom: [{secretRef: {name: creds}}, {configMapRef: {name: settings}}]
`
	// pathsBaseYAML also holds a Service that nothing else names, which is in the
	// graph only when this is read.
	pathsBaseYAML = `
apiVersion: v1
kind: Secret
metadata: {name: creds}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: settings}
---
apiVersion: v1
kind: Service
metadata: {name: front}
spec: {selector: {app: web}}
`
	pathsComment       = "# nothing here\n"
	pathsKustomization = "resources: [app.yaml]\n"
	noObjectsAnywhere  = "Error: no Kubernetes objects in any input\n"
)

// pathsDir holds the files that the cases name, and base/ with pathsBaseYAML.
func pathsDir(t *testing.T) (dir, app, base string) {
	t.Helper()
	dir = writeDir(t, map[string]string{
		"app.yaml":           pathsAppYAML,
		"base.yaml":          pathsBaseYAML,
		"comment.yaml":       pathsComment,
		"kustomization.yaml": pathsKustomization,
		"values.yaml":        valuesYAML,
		"broken.yaml":        "kind: [\n",
	})
	return dir, filepath.Join(dir, "app.yaml"), filepath.Join(dir, "base.yaml")
}

func brokenPaths() wantReport {
	return wantReport{
		found: []string{
			"default/Deployment/web -> default/ConfigMap/settings (envFrom)",
			"default/Deployment/web -> default/Secret/creds (envFrom)",
		},
		summary: "2 broken references",
	}
}

// pathNotices are the lines that stderr holds for the files of dir that have no
// object, in the order that the cases name them.
func pathNotices(dir string) string {
	return "warning: " + filepath.Join(dir, "comment.yaml") + ": no Kubernetes objects\n" +
		"warning: " + filepath.Join(dir, "kustomization.yaml") +
		": files are read as written; for the built result run kustomize build\n" +
		"warning: " + filepath.Join(dir, "values.yaml") + ": document 1: missing kind\n"
}

func TestPaths_Check(t *testing.T) {
	dir, app, base := pathsDir(t)
	folder := writeDir(t, map[string]string{"base.yaml": pathsBaseYAML})
	whole := wantReport{}

	tests := []struct {
		name  string
		stdin string
		args  []string
		want  wantReport
	}{
		{name: "one path alone", args: []string{app},
			want: wantReport{found: brokenPaths().found, summary: brokenPaths().summary, file: app, line: 2}},
		{name: "two files", args: []string{app, base}, want: whole},
		{name: "in the other order", args: []string{base, app}, want: whole},
		{name: "a file and a folder", args: []string{app, folder}, want: whole},
		{name: "a file and stdin", stdin: pathsBaseYAML, args: []string{app, "-"}, want: whole},
		{name: "stdin and a file", stdin: pathsAppYAML, args: []string{"-", base}, want: whole},
		{name: "a namespace for all", args: []string{"-n", "shop", app, base}, want: whole},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCheck(t, tt.stdin, tt.want, tt.args...)
		})
	}

	t.Run("no stdin unless named", func(t *testing.T) {
		code, _, stderr := runWith(t, unread{t}, "check", app, base)

		assert.Equal(t, exitOK, code, stderr)
	})

	t.Run("stdin named at a terminal is read", func(t *testing.T) {
		code, _, stderr := runWith(t, terminal{strings.NewReader(pathsBaseYAML)}, "check", app, "-")

		assert.Equal(t, exitOK, code, stderr)
	})

	t.Run("an exclusion for all", func(t *testing.T) {
		code, stdout, stderr := run(t, "", "check", "--exclude", "Deployment", app, filepath.Join(dir, "comment.yaml"), "-q")

		assert.Equal(t, exitOK, code, stderr)
		assert.Contains(t, stdout, "0 broken references")
	})
}

// A file is read as a folder reads it when there are several, so that a shell
// glob works.
func TestPaths_FilesAsAFolderReadsThem(t *testing.T) {
	dir, app, base := pathsDir(t)
	file := func(name string) string { return filepath.Join(dir, name) }
	without := []string{file("comment.yaml"), file("kustomization.yaml"), file("values.yaml")}

	t.Run("one notice each, and the good file decides", func(t *testing.T) {
		code, stdout, stderr := run(t, "", append([]string{"check", app}, without...)...)

		assert.Equal(t, exitFound, code)
		assert.Contains(t, stdout, brokenPaths().summary)
		assert.Equal(t, pathNotices(dir), stderr)
	})

	t.Run("quiet", func(t *testing.T) {
		code, _, stderr := run(t, "", append([]string{"check", "-q", app, base}, without...)...)

		assert.Equal(t, exitOK, code)
		assert.Empty(t, stderr)
	})

	t.Run("no object in any", func(t *testing.T) {
		code, stdout, stderr := run(t, "", append([]string{"check"}, without...)...)

		assert.Equal(t, exitError, code)
		assert.Empty(t, stdout)
		assert.Equal(t, pathNotices(dir)+noObjectsAnywhere, stderr)
	})

	t.Run("notices in the order of the arguments", func(t *testing.T) {
		_, _, stderr := run(t, "", "analyze", file("values.yaml"), app, file("comment.yaml"))

		lines := strings.SplitAfter(pathNotices(dir), "\n")
		assert.True(t, strings.HasPrefix(stderr, lines[2]+lines[0]), stderr)
	})

	t.Run("a name that a folder passes over is read", func(t *testing.T) {
		other := filepath.Join(writeDir(t, map[string]string{".base.txt": pathsBaseYAML}), ".base.txt")

		code, _, stderr := run(t, "", "check", app, other)

		assert.Equal(t, exitOK, code, stderr)
		assert.Empty(t, stderr)
	})

	// With one path, a file must hold objects alone, as before.
	alone := []struct{ name, want string }{
		{name: "comment.yaml", want: "no Kubernetes objects in " + file("comment.yaml")},
		{name: "kustomization.yaml", want: file("kustomization.yaml") + ": document 1: missing kind"},
		{name: "values.yaml", want: file("values.yaml") + ": document 1: missing kind"},
	}
	for _, tt := range alone {
		t.Run("alone "+tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, "", "check", file(tt.name))

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, tt.want)
			assert.NotContains(t, stderr, "warning: ")
		})
	}
}

// An error in any path is the error of the run, and names the path.
func TestPaths_Errors(t *testing.T) {
	dir, app, _ := pathsDir(t)
	absent := filepath.Join(dir, "absent.yaml")
	broken := filepath.Join(dir, "broken.yaml")
	empty := writeDir(t, map[string]string{"values.yaml": valuesYAML})
	chart := writeDir(t, map[string]string{"Chart.yaml": "apiVersion: v2\nname: c\n"})

	tests := []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{name: "a second path that is absent", args: []string{app, absent}, want: "failed to read input file: stat " + absent},
		{name: "broken YAML", args: []string{app, broken}, want: broken + ": document 1: "},
		{name: "a folder without objects", args: []string{app, empty}, want: "no Kubernetes objects found under " + empty},
		{name: "a Helm chart", args: []string{app, chart}, want: chart + " is a Helm chart"},
		{name: "empty stdin", args: []string{app, "-"}, want: "stdin was empty"},
		{name: "stdin with comments only", stdin: pathsComment, args: []string{app, "-"}, want: "no Kubernetes objects in stdin"},
		{name: "stdin that is no object", stdin: valuesYAML, args: []string{app, "-"}, want: "stdin: document 1: missing kind"},
	}

	commands := map[string]func(paths []string) []string{
		"analyze": func(paths []string) []string { return append([]string{"analyze"}, paths...) },
		"check":   func(paths []string) []string { return append([]string{"check"}, paths...) },
		"why": func(paths []string) []string {
			args := []string{"why", "web"}
			for _, path := range paths {
				args = append(args, "--file", path)
			}
			return args
		},
	}

	for command, args := range commands {
		for _, tt := range tests {
			t.Run(command+" "+tt.name, func(t *testing.T) {
				code, stdout, stderr := run(t, tt.stdin, args(tt.args)...)

				assert.Equal(t, exitError, code)
				assert.Empty(t, stdout)
				assert.Contains(t, stderr, tt.want)
			})
		}
	}
}

func TestPaths_Usage(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent")

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "stdin twice to analyze", args: []string{"analyze", "-", "-"}, want: "only one input can be stdin"},
		{name: "stdin twice to check", args: []string{"check", "-", absent, "-"}, want: "only one input can be stdin"},
		{name: "stdin twice to why", args: []string{"why", "x", "-f", "-", "-f", "-"}, want: "only one input can be stdin"},
		{name: "cluster with two paths", args: []string{"check", "--cluster", absent, absent}, want: "--cluster and PATH are mutually exclusive"},
		{name: "cluster with two files", args: []string{"why", "x", "--cluster", "-f", "a", "-f", "b"}, want: "--cluster and --file are mutually exclusive"},
		{name: "an empty second path", args: []string{"check", absent, ""}, want: "PATH is empty"},
		{name: "an empty second file", args: []string{"why", "x", "-f", absent, "-f", ""}, want: "--file is empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runWith(t, unread{t}, tt.args...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, "Error: "+tt.want+"\nRun 'cartographer "+tt.args[0]+" --help' for usage.\n")
		})
	}
}

// diff takes one input for each side, and reads it as one path is read.
func TestPaths_DiffReadsEachSideAlone(t *testing.T) {
	dir, app, _ := pathsDir(t)

	code, stdout, stderr := run(t, "", "diff", filepath.Join(dir, "values.yaml"), app)

	assert.Equal(t, exitError, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "values.yaml: document 1: missing kind")
}

func TestPaths_Why(t *testing.T) {
	_, app, base := pathsDir(t)

	t.Run("two files", func(t *testing.T) {
		got := assertWhy(t, "", "Secret/creds", "--file", app, "-f", base)

		assert.Equal(t, []string{"Secret/creds", "Deployment/web", "Service/front"}, treeNames(got))
	})

	t.Run("stdin and a file", func(t *testing.T) {
		got := assertWhy(t, pathsAppYAML, "Secret/creds", "-f", "-", "-f", base)

		assert.Equal(t, []string{"Secret/creds", "Deployment/web", "Service/front"}, treeNames(got))
	})

	t.Run("one file", func(t *testing.T) {
		got := assertWhy(t, "", "Secret/creds", "--file", app)

		assert.Equal(t, []string{"Secret/creds", "Deployment/web"}, treeNames(got))
	})

	t.Run("a name with a comma is one file", func(t *testing.T) {
		comma := filepath.Join(writeDir(t, map[string]string{"a,b.yaml": pathsAppYAML}), "a,b.yaml")

		assertWhy(t, "", "Secret/creds", "-f", comma)
	})

	t.Run("help", func(t *testing.T) {
		assert.Contains(t, assertWhy(t, "", "--help"), "-f, --file file")
		assert.Contains(t, assertWhy(t, "", "--help"), "repeatable (default: stdin)")
	})
}

func TestPaths_Title(t *testing.T) {
	_, app, base := pathsDir(t)

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "one path", args: []string{app}, want: "app.yaml "},
		{name: "two", args: []string{app, base}, want: "app.yaml and 1 more "},
		{name: "three", args: []string{base, app, app}, want: "base.yaml and 2 more "},
		{name: "stdin first", args: []string{"-", base}, want: "stdin and 1 more "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, pathsAppYAML, append([]string{"analyze"}, tt.args...)...)

			require.Equal(t, exitOK, code, stderr)
			assert.True(t, strings.HasPrefix(stdout, tt.want), stdout)
			if len(tt.args) == 1 {
				assert.NotContains(t, stdout, " more")
			}
		})
	}
}

// "link/.." is the parent of what link points at, which dropping the two as
// text would not name.
func TestPaths_NamesAfterALink(t *testing.T) {
	// setup makes "link" lead to real/sub, beside real/manifests, with a
	// manifests folder of another content next to it.
	setup := func(t *testing.T) string {
		t.Helper()
		if runtime.GOOS == "windows" {
			t.Skip("Windows drops \"link/..\" itself")
		}
		root := t.TempDir()
		for _, dir := range []string{"real/sub", "real/manifests", "manifests"} {
			require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
		}
		writeFile(t, filepath.Join(root, "real/manifests/app.yaml"), brokenShop)
		writeFile(t, filepath.Join(root, "manifests/app.yaml"), lonelyYAML)
		require.NoError(t, os.Symlink("real/sub", filepath.Join(root, "link")))
		require.NoError(t, os.Symlink("real", filepath.Join(root, "alias")))
		t.Chdir(root)
		return root
	}

	marks := []struct{ name, path, mark string }{
		{name: "a folder", path: "link/../manifests", mark: "link/../manifests/app.yaml"},
		{name: "a file", path: "link/../manifests/app.yaml", mark: "link/../manifests/app.yaml"},
		{name: "a file without a link", path: "./real//sub/../manifests/app.yaml", mark: "real/manifests/app.yaml"},
	}
	for _, tt := range marks {
		t.Run("the annotation of "+tt.name, func(t *testing.T) {
			setup(t)

			code, stdout, stderr := run(t, "", "check", tt.path, "-o", "github")

			require.Equal(t, exitFound, code, stderr)
			assert.Contains(t, stdout, "::error file="+tt.mark+",line=")
		})
	}

	titles := []struct{ name, cwd, path, title string }{
		{name: "the parent of a link", path: "link/..", title: "real"},
		{name: "a folder below it", path: "link/../manifests/.", title: "manifests"},
		{name: "the parent of a folder", path: "real/sub/..", title: "real"},
		{name: "the parent from a linked folder", cwd: "link", path: "..", title: "real"},
		{name: "a linked folder itself", cwd: "alias", path: ".", title: "alias"},
		{name: "a linked folder by name", path: "alias", title: "alias"},
	}
	for _, tt := range titles {
		t.Run("the title of "+tt.name, func(t *testing.T) {
			root := setup(t)
			t.Chdir(filepath.Join(root, tt.cwd))

			code, stdout, stderr := run(t, "", "analyze", tt.path)

			require.Equal(t, exitOK, code, stderr)
			assert.True(t, strings.HasPrefix(stdout, tt.title+" "), stdout)
		})
	}
}

func TestPaths_Analyze_EveryFormat(t *testing.T) {
	_, _, base := pathsDir(t)
	both := resources{present: []string{"Deployment/web", "Secret/creds", "ConfigMap/settings", "Service/front"}}

	t.Run("two paths", func(t *testing.T) {
		assertEveryFormat(t, pathsAppYAML, both, both, base)
	})

	t.Run("the first alone", func(t *testing.T) {
		first := resources{
			present: []string{"Deployment/web", "Secret/creds", "ConfigMap/settings"},
			absent:  []string{"Service/front"},
		}
		assertEveryFormat(t, pathsAppYAML, first, first)
	})

	t.Run("tree", func(t *testing.T) {
		_, app, _ := pathsDir(t)

		code, two, stderr := run(t, "", "analyze", app, base)
		require.Equal(t, exitOK, code, stderr)
		_, one, _ := run(t, "", "analyze", app)

		assertNamed(t, []byte(two), both)
		assert.NotContains(t, one, "Service/front")
	})

	// A reference from one path to an object in another is to what is declared.
	t.Run("declared", func(t *testing.T) {
		_, app, _ := pathsDir(t)

		assert.NotContains(t, string(graphOf(t, "json", "", app, base)), `"declared": false`)
		assert.Contains(t, string(graphOf(t, "json", "", app)), `"declared": false`)
		assert.NotContains(t, string(graphOf(t, "dot", "", app, base)), "not in input")
		assert.Contains(t, string(graphOf(t, "dot", "", app)), "not in input")
	})
}
