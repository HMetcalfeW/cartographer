package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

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
		"~ resource shop/Deployment/api\n" +
		"+ link shop/Deployment/api -> shop/ConfigMap/api-flags (envFrom)\n" +
		"- link shop/Deployment/api -> shop/Secret/api-legacy (envFrom)\n" +
		"3 resources and 2 links changed\n"
	noChangesJSON = `{"schemaVersion":1,"resources":{"added":[],"removed":[],"changed":[]},` +
		`"links":{"added":[],"removed":[]},"broken":[],"fixed":[]}`
	noChanges = "<!-- cartographer-diff -->\nNo dependency changes.\n"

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
			"resources":{"added":["shop/ConfigMap/api-flags"],"removed":["shop/Secret/api-legacy"],
				"changed":[{"id":"shop/Deployment/api","neededBy":[]}]},
			"links":{
				"added":[{"from":"shop/Deployment/api","to":"shop/ConfigMap/api-flags","reason":"envFrom"}],
				"removed":[{"from":"shop/Deployment/api","to":"shop/Secret/api-legacy","reason":"envFrom"}]},
			"broken":[],"fixed":[]}`, out)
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
		assert.Empty(t, assertDiff(t, exitOK, "", before, after, "--exclude", "Secret,ConfigMap,Deployment"))
	})

	t.Run("config", func(t *testing.T) {
		config := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, config, "exclude:\n  kinds: [Secret, ConfigMap, Deployment]\n")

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
	assert.Contains(t, out, "its own labels do not count")
	assert.Contains(t, out, "Compare rendered manifests on both sides")
	assert.Contains(t, out, "helm get manifest shop > old.yaml")
	assert.Contains(t, out, "-f values.yaml --no-hooks | cartographer diff old.yaml -")
	assert.NotContains(t, out, "live.yaml")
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

const (
	changedOld = `
apiVersion: v1
kind: ConfigMap
metadata: {name: api-config, namespace: shop, labels: {helm.sh/chart: api-1.0.0}}
data: {level: info}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop, labels: {helm.sh/chart: api-1.0.0}}
spec:
  replicas: 2
  template:
    spec:
      containers:
        - name: api
          envFrom: [{configMapRef: {name: api-config}}]
`
	changedText = "~ resource shop/ConfigMap/api-config\n" +
		"    needed by shop/Deployment/api (envFrom)\n" +
		"1 resource changed\n"
)

// changedInputs returns changedOld and a copy in which only the data of the
// ConfigMap differs, beside its chart label.
func changedInputs(t *testing.T) (before, after string) {
	t.Helper()
	edited := strings.NewReplacer("level: info", "level: debug", "api-1.0.0", "api-1.1.0").Replace(changedOld)
	return writeTestInput(t, changedOld), writeTestInput(t, edited)
}

func TestDiffCommand_Changed_Text(t *testing.T) {
	before, after := changedInputs(t)

	assert.Equal(t, changedText, assertDiff(t, exitFound, "", before, after))
}

func TestDiffCommand_Changed_JSON(t *testing.T) {
	before, after := changedInputs(t)

	out := assertDiff(t, exitFound, "", before, after, "-o", "json")

	assert.JSONEq(t, `{"schemaVersion":1,
		"resources":{"added":[],"removed":[],"changed":[
			{"id":"shop/ConfigMap/api-config",
			 "neededBy":[{"from":"shop/Deployment/api","reason":"envFrom","changed":false}]}]},
		"links":{"added":[],"removed":[]},"broken":[],"fixed":[]}`, out)
}

func TestDiffCommand_Changed_Markdown(t *testing.T) {
	before, after := changedInputs(t)

	out := assertDiff(t, exitFound, "", before, after, "-o", "markdown")

	assert.Equal(t, "<!-- cartographer-diff -->\n"+
		"### Resources: 0 added, 0 removed, 1 changed · Links: 0 added, 0 removed\n\n"+
		"| Change | Resource | Depends on | Reason |\n"+
		"| --- | --- | --- | --- |\n"+
		"| ~ resource | `shop/ConfigMap/api-config` |  |  |\n"+
		"| needs it | `shop/Deployment/api` | `shop/ConfigMap/api-config` | `envFrom` |\n", out)
}

func TestDiffCommand_Changed_MetadataOnly(t *testing.T) {
	before := writeTestInput(t, changedOld)
	after := writeTestInput(t, strings.ReplaceAll(changedOld, "api-1.0.0", "api-1.1.0"))

	for format, want := range map[string]string{"text": "", "markdown": noChanges} {
		t.Run(format, func(t *testing.T) {
			assert.Equal(t, want, assertDiff(t, exitOK, "", before, after, "-o", format))
		})
	}
	t.Run("json", func(t *testing.T) {
		assert.JSONEq(t, noChangesJSON, assertDiff(t, exitOK, "", before, after, "-o", "json"))
	})
}

// The same objects written as YAML and as JSON are no change, numbers included.
func TestDiffCommand_Changed_YAMLAgainstJSON(t *testing.T) {
	after := `{"apiVersion": "v1", "kind": "List", "items": [
		{"apiVersion": "v1", "kind": "ConfigMap",
		 "metadata": {"name": "api-config", "namespace": "shop"}, "data": {"level": "info"}},
		{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "api", "namespace": "shop"},
		 "spec": {"replicas": 2, "template": {"spec": {"containers": [
			{"name": "api", "envFrom": [{"configMapRef": {"name": "api-config"}}]}]}}}}]}`

	assert.Empty(t, assertDiff(t, exitOK, "", writeTestInput(t, changedOld), writeTestInput(t, after)))
}

func TestDiffCommand_Changed_Exclude(t *testing.T) {
	before, after := changedInputs(t)

	t.Run("the changed object", func(t *testing.T) {
		assert.Empty(t, assertDiff(t, exitOK, "", before, after, "--exclude", "ConfigMap"))
	})

	t.Run("a dependent", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "--exclude", "Deployment")

		assert.Equal(t, "~ resource shop/ConfigMap/api-config\n1 resource changed\n", out)
	})
}

func TestDiffCommand_Changed_NoValues(t *testing.T) {
	secret := func(value string) string {
		return writeTestInput(t, "apiVersion: v1\nkind: Secret\nmetadata: {name: creds, namespace: shop}\n"+
			"stringData: {marker-key: "+value+"}\n")
	}
	before, after := secret("marker-old"), secret("marker-new")

	for _, format := range diffFormats {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, "", "diff", before, after, "-o", format, "-v")

			assert.Equal(t, exitFound, code)
			assert.Contains(t, stdout, "shop/Secret/creds")
			assert.Contains(t, stderr, "Compared graphs")
			assert.NotContains(t, stdout+stderr, "marker-")
		})
	}
}

// Without -o, the extension of --out picks the format of the changes.
func TestDiffCommand_FormatFromExtension(t *testing.T) {
	before, after := writeTestInput(t, diffOld), writeTestInput(t, diffNew)

	tests := []struct {
		file   string
		args   []string
		format string
	}{
		{file: "changes.json", format: formatJSON},
		{file: "CHANGES.JSON", format: formatJSON},
		{file: "comment.md", format: formatMarkdown},
		{file: "comment.markdown", format: formatMarkdown},
		{file: "COMMENT.Md", format: formatMarkdown},
		{file: "changes.txt", format: formatText},
		{file: "changes", format: formatText},
		{file: "changes.log", format: formatText},
		{file: "changes.json", args: []string{"-o", "text"}, format: formatText},
		{file: "comment.md", args: []string{"-o", "json"}, format: formatJSON},
		{file: "changes.txt", args: []string{"-o", "markdown"}, format: formatMarkdown},
	}
	for _, tt := range tests {
		t.Run(strings.Join(append([]string{tt.file}, tt.args...), " "), func(t *testing.T) {
			want := assertDiff(t, exitFound, "", before, after, "-o", tt.format)
			file := filepath.Join(t.TempDir(), tt.file)

			args := append([]string{before, after, "--out", file}, tt.args...)
			assert.Empty(t, assertDiff(t, exitFound, "", args...))

			assertContent(t, file, want)
		})
	}

	t.Run("no --out is text on stdout", func(t *testing.T) {
		assert.Equal(t, diffText, assertDiff(t, exitFound, "", before, after))
	})

	for _, format := range []string{"xml", ""} {
		t.Run("unknown format "+strconv.Quote(format), func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "changes.json")
			message := fmt.Sprintf("unknown output format %q: use text, json or markdown", format)

			assertDiffError(t, "", message, before, after, "-o", format, "--out", file)

			assert.NoFileExists(t, file)
		})
	}

	t.Run("help", func(t *testing.T) {
		out := assertDiff(t, exitOK, "", "--help")

		assert.Contains(t, out, "-o, --output format")
		assert.Contains(t, out, "Output format: text, json or markdown (default: from the extension of --out, else text)")
		assert.NotContains(t, out, `(default "text")`)
	})
}

func TestDiffCommand_OutIsInput(t *testing.T) {
	t.Run("both sides read one file and nothing changed", func(t *testing.T) {
		input := writeTestInput(t, diffOld)

		assertRefused(t, input, map[string]string{input: diffOld}, "diff", input, input)
	})

	t.Run("a file in the NEW folder", func(t *testing.T) {
		before := writeDir(t, map[string]string{"app.yaml": diffOld})
		after := writeDir(t, map[string]string{"app.yaml": diffNew})
		out := filepath.Join(after, "app.yaml")

		assertRefused(t, out, map[string]string{out: diffNew}, "diff", before, after)
	})
}
