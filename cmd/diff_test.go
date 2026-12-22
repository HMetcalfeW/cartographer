package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	diffOld = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          image: api:1
          envFrom: [{secretRef: {name: api-legacy}}]
---
apiVersion: v1
kind: Secret
metadata: {name: api-legacy, namespace: shop}
`
	diffNew = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          image: api:2
          envFrom: [{configMapRef: {name: api-flags}}]
---
apiVersion: v1
kind: ConfigMap
metadata: {name: api-flags, namespace: shop}
`
	diffText = "+ resource shop/ConfigMap/api-flags\n" +
		"- resource shop/Secret/api-legacy\n" +
		"+ link shop/Deployment/api -> shop/ConfigMap/api-flags (envFrom)\n" +
		"- link shop/Deployment/api -> shop/Secret/api-legacy (envFrom)\n" +
		"2 resources and 2 links changed\n"
	noChangesJSON = `{"schemaVersion":1,"resources":{"added":[],"removed":[]},"links":{"added":[],"removed":[]}}`
	noChanges     = "<!-- cartographer-diff -->\nNo dependency changes.\n"

	// unwritten names no namespace, and written names shop.
	unwritten = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: flags}\n"
	written   = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: flags, namespace: shop}\n"
)

// assertDiff runs "diff args" and asserts the exit code and an empty stderr.
func assertDiff(t *testing.T, code int, stdin string, args ...string) string {
	t.Helper()
	got, stdout, stderr := run(t, stdin, append([]string{"diff"}, args...)...)

	require.Equal(t, code, got, stderr)
	assert.Empty(t, stderr)
	return stdout
}

// assertDiffError asserts that "diff args" exits 2 with message and no output.
func assertDiffError(t *testing.T, stdin, message string, args ...string) {
	t.Helper()
	code, stdout, stderr := run(t, stdin, append([]string{"diff"}, args...)...)

	assert.Equal(t, exitError, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, message)
}

func TestDiffCommand_Formats(t *testing.T) {
	before, after := writeTestInput(t, diffOld), writeTestInput(t, diffNew)

	t.Run("text is the default", func(t *testing.T) {
		assert.Equal(t, diffText, assertDiff(t, exitFound, "", before, after))
		assert.Equal(t, diffText, assertDiff(t, exitFound, "", before, after, "-o", "text"))
	})

	t.Run("OLD and NEW are not interchangeable", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", after, before)

		assert.Contains(t, out, "- resource shop/ConfigMap/api-flags\n")
		assert.Contains(t, out, "+ resource shop/Secret/api-legacy\n")
	})

	t.Run("json", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "-o", "json")

		assert.JSONEq(t, `{"schemaVersion":1,
			"resources":{"added":["shop/ConfigMap/api-flags"],"removed":["shop/Secret/api-legacy"]},
			"links":{
				"added":[{"from":"shop/Deployment/api","to":"shop/ConfigMap/api-flags","reason":"envFrom"}],
				"removed":[{"from":"shop/Deployment/api","to":"shop/Secret/api-legacy","reason":"envFrom"}]}}`, out)
		assert.True(t, strings.HasSuffix(out, "}\n"), "no line break at the end")
	})

	t.Run("markdown", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "-o", "markdown")

		assert.True(t, strings.HasPrefix(out, "<!-- cartographer-diff -->\n"), out)
		assert.Contains(t, out, "shop/ConfigMap/api-flags")
		assert.Contains(t, out, "shop/Secret/api-legacy")
	})

	identical := map[string]string{"text": "", "markdown": noChanges}
	for format, want := range identical {
		t.Run("nothing changed in "+format, func(t *testing.T) {
			assert.Equal(t, want, assertDiff(t, exitOK, "", before, before, "-o", format))
		})
	}

	t.Run("nothing changed in json", func(t *testing.T) {
		assert.JSONEq(t, noChangesJSON, assertDiff(t, exitOK, "", before, before, "-o", "json"))
	})

	t.Run("quiet keeps the changes and the exit code", func(t *testing.T) {
		assert.Equal(t, diffText, assertDiff(t, exitFound, "", before, after, "-q"))
		assert.Empty(t, assertDiff(t, exitOK, "", before, before, "-q"))
	})
}

func TestDiffCommand_Sources(t *testing.T) {
	oldDir := writeDir(t, map[string]string{"a.yaml": diffOld})
	newDir := writeDir(t, map[string]string{"b.yaml": diffNew})

	tests := []struct {
		name  string
		stdin string
		args  []string
	}{
		{name: "two directories", args: []string{oldDir, newDir}},
		{name: "stdin as OLD", stdin: diffOld, args: []string{"-", newDir}},
		{name: "stdin as NEW", stdin: diffNew, args: []string{oldDir, "-"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, diffText, assertDiff(t, exitFound, tt.stdin, tt.args...))
		})
	}
}

func TestDiffCommand_MovedNamespace(t *testing.T) {
	before := writeTestInput(t, written)
	after := writeTestInput(t, strings.Replace(written, "namespace: shop", "namespace: prod", 1))

	assert.Equal(t, "+ resource prod/ConfigMap/flags\n- resource shop/ConfigMap/flags\n2 resources changed\n",
		assertDiff(t, exitFound, "", before, after))
}

func TestDiffCommand_Namespace(t *testing.T) {
	bare, named := writeTestInput(t, unwritten), writeTestInput(t, written)

	for name, args := range map[string][]string{"OLD names none": {bare, named}, "NEW names none": {named, bare}} {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, assertDiff(t, exitOK, "", append(args, "-n", "shop")...))
			assert.Contains(t, assertDiff(t, exitFound, "", args...), "default/ConfigMap/flags")
		})
	}
}

func TestDiffCommand_Exclude(t *testing.T) {
	before, after := writeTestInput(t, diffOld), writeTestInput(t, diffNew)

	for name, args := range map[string][]string{"removed from OLD": {before, after}, "added by NEW": {after, before}} {
		t.Run(name, func(t *testing.T) {
			out := assertDiff(t, exitFound, "", append(args, "--exclude", "Secret")...)

			assert.NotContains(t, out, "api-legacy")
			assert.Contains(t, out, "api-flags")
		})
	}

	t.Run("all that changed", func(t *testing.T) {
		assert.Empty(t, assertDiff(t, exitOK, "", before, after, "--exclude", "Secret,ConfigMap"))
	})

	t.Run("config", func(t *testing.T) {
		config := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, config, "exclude:\n  kinds: [Secret, ConfigMap]\n")

		assert.Empty(t, assertDiff(t, exitOK, "", before, after, "--config", config))
	})
}

func TestDiffCommand_Out(t *testing.T) {
	before, after := writeTestInput(t, diffOld), writeTestInput(t, diffNew)

	for _, format := range diffFormats {
		for name, tt := range map[string]struct {
			after string
			code  int
		}{"changed": {after, exitFound}, "unchanged": {before, exitOK}} {
			t.Run(format+" "+name, func(t *testing.T) {
				file := filepath.Join(t.TempDir(), "changes")
				writeFile(t, file, "left from an earlier run")
				onStdout := assertDiff(t, tt.code, "", before, tt.after, "-o", format)

				assert.Empty(t, assertDiff(t, tt.code, "", before, tt.after, "-o", format, "--out", file))

				data, err := os.ReadFile(file)
				require.NoError(t, err)
				assert.Equal(t, onStdout, string(data))
			})
		}
	}

	t.Run("a new file when nothing changed", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "changes")

		assertDiff(t, exitOK, "", before, before, "--out", file)

		assert.FileExists(t, file)
	})

	t.Run("- is stdout", func(t *testing.T) {
		assert.Equal(t, diffText, assertDiff(t, exitFound, "", before, after, "--out", "-"))
	})

	t.Run("that cannot be written", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "absent", "changes")

		assertDiffError(t, "", "failed to write", before, after, "--out", file)
	})
}

func TestDiffCommand_UnreadableSide(t *testing.T) {
	good := writeTestInput(t, diffOld)
	absent := filepath.Join(t.TempDir(), "absent")
	broken := writeTestInput(t, "a: [")
	objectless := writeTestInput(t, "---\n")
	emptyDir := t.TempDir()

	for _, bad := range []struct{ name, path, want string }{
		{"absent", absent, "failed to read input file: stat " + absent},
		{"not YAML", broken, "failed to parse YAML content: " + broken},
		{"without objects", objectless, "no Kubernetes objects in " + objectless},
		{"an empty directory", emptyDir, "no Kubernetes objects found under " + emptyDir},
	} {
		t.Run(bad.name+" as OLD", func(t *testing.T) {
			assertDiffError(t, "", bad.want, bad.path, good)
		})
		t.Run(bad.name+" as NEW", func(t *testing.T) {
			assertDiffError(t, "", bad.want, good, bad.path)
		})
	}

	for name, args := range map[string][]string{"OLD": {"-", good}, "NEW": {good, "-"}} {
		t.Run("empty stdin as "+name, func(t *testing.T) {
			assertDiffError(t, "", "stdin was empty", args...)
		})
		t.Run("stdin without objects as "+name, func(t *testing.T) {
			assertDiffError(t, "---\n", "no Kubernetes objects in stdin", args...)
		})
	}
}

func TestDiffCommand_Notices(t *testing.T) {
	files := map[string]string{"shop.yaml": diffOld, "kustomization.yaml": "resources: []\n"}
	before, after := writeDir(t, files), writeDir(t, files)

	code, stdout, stderr := run(t, "", "diff", before, after)

	assert.Equal(t, exitOK, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "warning: "+filepath.Join(before, "kustomization.yaml"))
	assert.Contains(t, stderr, "warning: "+filepath.Join(after, "kustomization.yaml"))

	assert.Empty(t, assertDiff(t, exitOK, "", before, after, "-q"))
}

// A wrong command line is reported before anything is read.
func TestDiffCommand_UsageErrors(t *testing.T) {
	const usage = "Run 'cartographer diff --help' for usage."
	absent := filepath.Join(t.TempDir(), "absent")

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "no argument", want: "accepts 2 arg(s), received 0"},
		{name: "one argument", args: []string{absent}, want: "received 1"},
		{name: "three arguments", args: []string{"-", absent, absent}, want: "received 3"},
		{name: "empty OLD", args: []string{"", "-"}, want: "OLD is empty"},
		{name: "empty NEW", args: []string{"-", ""}, want: "NEW is empty"},
		{name: "stdin twice", args: []string{"-", "-"}, want: "only one of OLD and NEW can be stdin"},
		{name: "cluster", args: []string{"--cluster", "-", absent}, want: "unknown flag: --cluster"},
		{name: "all namespaces", args: []string{"-A", "-", absent}, want: "unknown shorthand flag: 'A'"},
		{name: "context", args: []string{"--context", "x", "-", absent}, want: "unknown flag: --context"},
		{name: "unknown flag", args: []string{"--bogus", "-", absent}, want: "unknown flag: --bogus"},
		{name: "empty --out", args: []string{"--out", "", "-", absent}, want: "--out is empty"},
		{name: "empty --out=", args: []string{"--out=", "-", absent}, want: "--out is empty"},
		{name: "format", args: []string{"-o", "yaml", "-", absent}, want: `unknown output format "yaml": use text, json or markdown`},
		{name: "exclude", args: []string{"--exclude", "Sec*", "-", absent}, want: "--exclude: invalid kind"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runWith(t, unread{t}, append([]string{"diff"}, tt.args...)...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, tt.want)
			assert.Contains(t, stderr, usage)
		})
	}
}

func TestDiffCommand_Help(t *testing.T) {
	out := assertDiff(t, exitOK, "", "--help")

	assert.Contains(t, out, "diff OLD NEW")
	assert.Contains(t, out, "Examples:")
	assert.Contains(t, out, "The exit code is 0 when nothing changed, 1 when something did, and 2 on an\nerror.")
	assert.Contains(t, out, "Namespace of objects that name none")
	assert.NotContains(t, out, "--cluster")
}

func TestDiffCommand_ControlCharacters(t *testing.T) {
	before := writeTestInput(t, unwritten)
	after := writeTestInput(t, "apiVersion: v1\nkind: Secret\nmetadata: {name: \"s\\e[31m\"}\n")

	for _, format := range diffFormats {
		t.Run(format, func(t *testing.T) {
			out := assertDiff(t, exitFound, "", before, after, "-o", format)

			assert.NotContains(t, out, "\x1b")
			if format == formatJSON {
				assert.True(t, json.Valid([]byte(out)), out)
			}
		})
	}
}

func TestRejectEmptyOut(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		message string
	}{
		{name: "not given"},
		{name: "a file", args: []string{"--out", "f"}},
		{name: "stdout", args: []string{"--out", "-"}},
		{name: "empty", args: []string{"--out", ""}, message: "--out is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.Flags().String("out", "", "")
			require.NoError(t, cmd.ParseFlags(tt.args))

			err := rejectEmptyOut(cmd)

			if tt.message == "" {
				assert.NoError(t, err)
				return
			}
			var usage usageError
			assert.ErrorAs(t, err, &usage)
			assert.EqualError(t, err, tt.message)
		})
	}
}
