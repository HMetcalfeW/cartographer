package parser

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// shopExample is a copy of examples/shop.yaml.
const shopExample = `# A small shop with one broken reference: CronJob "backup" mounts the
# ConfigMap "backup-script", and no file declares it.
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: shop
  namespace: shop
spec:
  rules:
    - host: shop.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: api
                port:
                  number: 80
---
apiVersion: v1
kind: Service
metadata:
  name: api
  namespace: shop
spec:
  selector:
    app: api
  ports:
    - port: 80
      targetPort: 8080
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: shop
spec:
  replicas: 2
  selector:
    matchLabels:
      app: api
  template:
    metadata:
      labels:
        app: api
    spec:
      containers:
        - name: api
          image: ghcr.io/example/shop-api:1.4.0
          env:
            - name: DB_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: db-creds
                  key: password
          envFrom:
            - configMapRef:
                name: api-config
---
apiVersion: batch/v1
kind: CronJob
metadata:
  name: backup
  namespace: shop
spec:
  schedule: "0 2 * * *"
  jobTemplate:
    spec:
      template:
        spec:
          restartPolicy: OnFailure
          containers:
            - name: backup
              image: postgres:latest
              command: ["sh", "/scripts/backup.sh"]
              env:
                - name: PGPASSWORD
                  valueFrom:
                    secretKeyRef:
                      name: db-creds
                      key: password
              volumeMounts:
                - name: script
                  mountPath: /scripts
          volumes:
            - name: script
              configMap:
                name: backup-script
---
apiVersion: v1
kind: Secret
metadata:
  name: db-creds
  namespace: shop
type: Opaque
stringData:
  password: example-only
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: api-config
  namespace: shop
data:
  LOG_LEVEL: info
`

// sourced is a ConfigMap of three lines.
func sourced(name string) string {
	return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + "}\n"
}

func sourcedJSON(name string) string {
	return `{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "` + name + `"}}`
}

func crlf(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }

// inOrder returns the source of each of objs, and fails unless each has one.
func inOrder(t *testing.T, objs []*unstructured.Unstructured, sources Sources) []Source {
	t.Helper()
	require.Len(t, sources, len(objs))
	var found []Source
	for _, obj := range objs {
		_, known := sources[obj]
		require.True(t, known)
		found = append(found, sources[obj])
	}
	return found
}

func lines(numbers ...int) []Source {
	var sources []Source
	for _, n := range numbers {
		sources = append(sources, Source{Line: n})
	}
	return sources
}

func assertSources(t *testing.T, input string, want []Source) {
	t.Helper()
	objs, sources, err := ParseYAML([]byte(input))

	require.NoError(t, err)
	assert.Equal(t, want, inOrder(t, objs, sources))
}

func TestParseYAML_Sources_ShopExample(t *testing.T) {
	assertSources(t, shopExample, lines(3, 21, 33, 61, 91, 100))
}

func TestParseYAML_Sources_Lines(t *testing.T) {
	a, b := sourced("a"), sourced("b")
	blockScalar := a + "data:\n  x: |\n    ---\n    y\n---\n" + b

	tests := []struct {
		name  string
		input string
		want  []Source
	}{
		{name: "plain documents", input: a + "---\n" + b, want: lines(1, 5)},
		{name: "leading comments and blanks", input: "# one\n\n   \n\n  # two\n" + a, want: lines(6)},
		{name: "comments after a separator", input: a + "---\n\n# c\n" + b, want: lines(1, 7)},
		{name: "CRLF", input: crlf("# c\n---\n" + a + "---\n" + b), want: lines(3, 7)},
		{name: "a leading separator", input: "---\n" + a, want: lines(2)},
		{name: "a leading separator twice", input: "---\n---\n" + a, want: lines(3)},
		{name: "separators in a row", input: a + "---\n---\n---\n" + b, want: lines(1, 7)},
		{name: "separators with a comment or blanks", input: a + "--- # next\n" + b + "---  \n" + a, want: lines(1, 5, 9)},
		{name: "a comment-only document", input: a + "---\n# nothing\n---\n" + b, want: lines(1, 7)},
		{name: "a YAML directive", input: "---\n%YAML 1.1\n---\n" + a, want: lines(4)},
		{name: "document end markers", input: a + "...\n---\n" + b + "... # end\n", want: lines(1, 6)},
		{name: "a directive after a document end", input: a + "...\n%YAML 1.1\n---\n" + b, want: lines(1, 7)},
		{name: "a byte order mark", input: "\ufeff# c\n" + a, want: lines(2)},
		{name: "a byte order mark and separators", input: "\ufeff---\n---\n" + a, want: lines(3)},
		{name: "no final newline", input: a + "---\n" + strings.TrimSuffix(b, "\n"), want: lines(1, 5)},
		{name: "a trailing separator", input: a + "---\n", want: lines(1)},
		{name: "an indented separator", input: blockScalar, want: lines(1, 9)},
		{name: "a flow mapping after blank lines", input: "\n\n{apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n---\n" + b,
			want: lines(3, 5)},
		{name: "list items share the line of the list",
			input: "# c\napiVersion: v1\nkind: List\nitems:\n- " + sourcedJSON("a") + "\n- " + sourcedJSON("b") + "\n---\n" + b,
			want:  lines(2, 2, 8)},
		{name: "a list in a list",
			input: a + "---\napiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: List\n  items:\n  - " +
				sourcedJSON("b") + "\n",
			want: lines(1, 5)},
		{name: "lists without items", input: "apiVersion: v1\nkind: List\nitems: []\n---\napiVersion: v1\nkind: List\n---\n" + a,
			want: lines(8)},
		{name: "a skipped empty mapping", input: "{}\n---\nnull\n---\n" + a, want: lines(5)},
		{name: "a JSON document", input: "\n\n  " + sourcedJSON("a"), want: lines(3)},
		{name: "a JSON stream", input: sourcedJSON("a") + "\n\n" + sourcedJSON("b") + sourcedJSON("c") + "\n",
			want: lines(1, 3, 3)},
		{name: "JSON values of several lines", input: crlf("{\n\"apiVersion\": \"v1\",\n\"kind\": \"ConfigMap\",\n" +
			"\"metadata\": {\"name\": \"a\"}\n}\nnull\n{\n\"apiVersion\": \"v1\", \"kind\": \"ConfigMap\",\n" +
			"\"metadata\": {\"name\": \"b\"}}\n"), want: lines(1, 7)},
		{name: "a JSON list", input: "\n{\"apiVersion\": \"v1\", \"kind\": \"List\", \"items\": [\n" +
			sourcedJSON("a") + ",\n" + sourcedJSON("b") + "]}", want: lines(2, 2)},
		{name: "JSON then YAML", input: sourcedJSON("a") + "\n---\n" + b, want: lines(1, 3)},
		{name: "JSON then YAML without a separator", input: sourcedJSON("a") + "\n" + b, want: lines(1, 2)},
		{name: "JSON then a separator on its line", input: sourcedJSON("a") + " ---\n" + b, want: lines(1, 2)},
		{name: "JSON then a comment document", input: sourcedJSON("a") + "\n# c\n---\n" + b, want: lines(1, 4)},
		{name: "a JSON stream then blank lines", input: sourcedJSON("a") + "\n" + sourcedJSON("b") + "\n\n\n",
			want: lines(1, 2)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertSources(t, tt.input, tt.want)
		})
	}
}

func TestParseYAML_Sources_Template(t *testing.T) {
	a, b := sourced("a"), sourced("b")
	list := "apiVersion: v1\nkind: List\nitems:\n- " + sourcedJSON("a") + "\n- " + sourcedJSON("b") + "\n"
	of := func(line int, template string) Source { return Source{Line: line, Template: template} }

	tests := []struct {
		name  string
		input string
		want  []Source
	}{
		{name: "Helm output",
			input: "---\n# Source: c/templates/a.yaml\n" + a + "---\n# Source: c/templates/b.yaml\n" + b,
			want:  []Source{of(3, "c/templates/a.yaml"), of(8, "c/templates/b.yaml")}},
		{name: "no separator before it", input: "# Source: a\n" + a, want: []Source{of(2, "a")}},
		{name: "CRLF, indented, with blanks around", input: "---\r\n  # Source: a b \r\n\r\n" + crlf(a),
			want: []Source{of(4, "a b")}},
		{name: "the last one counts", input: "# Source: a\n# Source: b\n" + a, want: []Source{of(3, "b")}},
		{name: "kept as written", input: "# Source: a,b:c%.yaml\n" + a, want: []Source{of(2, "a,b:c%.yaml")}},
		{name: "items of a list", input: "# Source: l\n" + list, want: []Source{of(2, "l"), of(2, "l")}},
		{name: "after JSON", input: sourcedJSON("a") + "\n---\n# Source: b\n" + b,
			want: []Source{of(1, ""), of(4, "b")}},
		{name: "no such comment", input: "---\n# a comment\n" + a, want: []Source{of(3, "")}},
		{name: "not after the first content line", input: "apiVersion: v1\n# Source: late\nkind: ConfigMap\nmetadata: {name: a}\n",
			want: []Source{of(1, "")}},
		{name: "not from a comment-only document", input: "# Source: a\n---\n" + a, want: []Source{of(3, "")}},
		{name: "not from the document before", input: "# Source: a\n" + a + "---\n" + b,
			want: []Source{of(2, "a"), of(6, "")}},
		{name: "not from other comments", input: "#Source: a\n# source: b\n# Source:\n" + a, want: []Source{of(4, "")}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertSources(t, tt.input, tt.want)
		})
	}
}

func TestParseYAML_Sources_EqualObjects(t *testing.T) {
	objs, sources, err := ParseYAML([]byte(sourced("a") + "---\n" + sourced("a")))

	require.NoError(t, err)
	require.Len(t, objs, 2)
	require.Equal(t, objs[0], objs[1])
	assert.Equal(t, lines(1, 5), inOrder(t, objs, sources))
}

func TestParseYAML_Sources_NoneWithAnError(t *testing.T) {
	tests := []struct{ name, input string }{
		{name: "invalid YAML", input: sourced("a") + "---\nkind: [\n"},
		{name: "not an object", input: sourced("a") + "---\nkind: ConfigMap\n"},
		{name: "a bad list item", input: sourced("a") + "---\nkind: List\napiVersion: v1\nitems: [1]\n"},
		{name: "a lost object", input: sourced("a") + sourced("b")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, sources, err := ParseYAML([]byte(tt.input))

			require.Error(t, err)
			assert.Nil(t, objs)
			assert.Nil(t, sources)
		})
	}
}

// numbered writes the number of each line where the line has an @.
func numbered(text string) string {
	split := strings.Split(text, "\n")
	for i := range split {
		split[i] = strings.ReplaceAll(split[i], "@", strconv.Itoa(i+1))
	}
	return strings.Join(split, "\n")
}

type declared struct{ document, line int }

// documentsOf returns what parseDocuments says of an input whose every object is
// a `kind: L<line>` without apiVersion: the number of each document, and the line
// that it names.
func documentsOf(data []byte) ([]declared, error) {
	var found []declared
	_, _, err := parseDocuments(data, "", func(why error) error {
		var d declared
		if _, err := fmt.Sscanf(why.Error(), "document %d: L%d is missing apiVersion", &d.document, &d.line); err != nil {
			return fmt.Errorf("%w: %w", err, why)
		}
		found = append(found, d)
		return nil
	})
	return found, err
}

// assertLocated asks for every step-th of documents, so that documents are also
// passed over.
func assertLocated(t *testing.T, data []byte, documents []declared, step int) {
	t.Helper()
	rest, starts := yamlPart(data)
	at := newLocator(data, rest, starts)
	for i := step - 1; i < len(documents); i += step {
		if got := at.locate(documents[i].document).Line; got != documents[i].line {
			assert.Equal(t, documents[i].line, got, "document %d of %q", documents[i].document, data)
		}
	}
}

// The lines go by the document numbers of parseDocuments.
func TestParseYAML_Sources_DocumentNumbers(t *testing.T) {
	const doc, value = "kind: L@", `{"kind": "L@"}`

	tests := []struct {
		name  string
		input string
		want  []int // the numbers of the documents
	}{
		{name: "plain", input: doc + "\n---\n" + doc, want: []int{1, 2}},
		{name: "separators three times", input: doc + "\n---\n---\n---\n" + doc, want: []int{1, 3}},
		{name: "comments first", input: "# c\n\n" + doc, want: []int{1}},
		{name: "CRLF", input: crlf(doc + "\n---\n" + doc), want: []int{1, 2}},
		{name: "a leading separator", input: "---\n" + doc, want: []int{1}},
		{name: "separators twice", input: "---\n---\n" + doc + "\n---\n---\n" + doc, want: []int{2, 3}},
		{name: "a comment-only document", input: doc + "\n---\n# c\n---\n" + doc, want: []int{1, 3}},
		{name: "a YAML directive", input: "---\n%YAML 1.1\n---\n" + doc, want: []int{2}},
		{name: "document ends", input: doc + "\n...\n---\n" + doc + "\n...", want: []int{1, 2}},
		{name: "a byte order mark", input: "\ufeff---\n---\n" + doc, want: []int{2}},
		{name: "empty documents", input: "null\n---\n{}\n---\n" + doc, want: []int{3}},
		{name: "a JSON stream", input: value + "\n" + value + "\n\n" + value, want: []int{1, 2, 3}},
		{name: "a null in a JSON stream", input: value + "\nnull\n" + value, want: []int{1, 3}},
		{name: "JSON then YAML", input: value + "\n---\n" + doc + "\n---\n---\n" + doc, want: []int{1, 2, 3}},
		{name: "JSON then comments", input: value + "\n# c\n---\n" + doc, want: []int{1, 3}},
		{name: "JSON then a separator on its line", input: value + " ---\n" + doc, want: []int{1, 2}},
		{name: "a flow mapping", input: "\n\n{kind: L@}\n---\n" + doc, want: []int{1, 2}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := []byte(numbered(tt.input))

			documents, err := documentsOf(data)

			require.NoError(t, err)
			var numbers []int
			for _, d := range documents {
				numbers = append(numbers, d.document)
			}
			require.Equal(t, tt.want, numbers)
			assertLocated(t, data, documents, 1)
			assertLocated(t, data, documents, 2)
		})
	}
}

// Every input of five such lines that can be read has the lines that its
// documents name. The mapping is a flow one, which no later line can add a key
// to, so that what is read of a document is what it begins with.
func TestParseYAML_Sources_EverySeparator(t *testing.T) {
	alphabet := []string{"---", "--- # c", "# c", "", "...", "%YAML 1.1", "null", "{kind: L@}", `{"kind": "L@"}`}
	const length = 5

	inputs := []string{""}
	for range length {
		var longer []string
		for _, input := range inputs {
			for _, line := range alphabet {
				longer = append(longer, input+line+"\n")
			}
		}
		inputs = longer
	}

	read := 0
	for _, input := range inputs {
		data := []byte(numbered(input))
		documents, err := documentsOf(data)
		if err != nil || len(documents) == 0 {
			continue
		}
		read++
		assertLocated(t, data, documents, 1)
		assertLocated(t, data, documents, 2)
		require.False(t, t.Failed(), "%q", data)
	}
	assert.Greater(t, read, 1000, "too few inputs can be read to show anything")
}

// writeSources writes files, by their paths below a new directory.
func writeSources(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	return dir
}

func TestParseDir_Sources(t *testing.T) {
	dir := writeSources(t, map[string]string{
		"a.yaml":        "kind: Values\n---\n# Source: c/a.yaml\n" + sourced("a"),
		"sub/b.json":    "\n" + sourcedJSON("b"),
		"sub/c.yaml":    sourced("c") + "---\n" + sourced("d"),
		"ignored.txt":   sourced("x"),
		"sub/none.yaml": "# nothing\n",
	})
	want := func(dir string) []Source {
		return []Source{
			{File: filepath.Join(dir, "a.yaml"), Line: 4, Template: "c/a.yaml"},
			{File: filepath.Join(dir, "sub", "b.json"), Line: 2},
			{File: filepath.Join(dir, "sub", "c.yaml"), Line: 1},
			{File: filepath.Join(dir, "sub", "c.yaml"), Line: 5},
		}
	}

	t.Run("each file, joined with the directory", func(t *testing.T) {
		objs, skipped, sources, err := ParseDir(dir)

		require.NoError(t, err)
		require.Len(t, skipped, 1)
		assert.Equal(t, want(dir), inOrder(t, objs, sources))
	})

	t.Run("a relative directory stays relative", func(t *testing.T) {
		t.Chdir(filepath.Dir(dir))
		relative := filepath.Base(dir)

		objs, _, sources, err := ParseDir("./" + relative + "/")

		require.NoError(t, err)
		assert.Equal(t, want(relative), inOrder(t, objs, sources))
	})

	t.Run("a symlinked directory is named as given", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "link")
		require.NoError(t, os.Symlink(dir, link))

		objs, _, sources, err := ParseDir(link)

		require.NoError(t, err)
		assert.Equal(t, want(link), inOrder(t, objs, sources))
	})

	t.Run("none without objects", func(t *testing.T) {
		_, _, sources, err := ParseDir(writeSources(t, map[string]string{"a.yaml": "kind: Values\n"}))

		require.Error(t, err)
		assert.Nil(t, sources)
	})

	t.Run("none with a file that fails", func(t *testing.T) {
		_, _, sources, err := ParseDir(writeSources(t, map[string]string{"a.yaml": sourced("a"), "b.yaml": "kind: [\n"}))

		require.Error(t, err)
		assert.Nil(t, sources)
	})
}

func TestParseFile_Sources(t *testing.T) {
	dir := writeSources(t, map[string]string{"a.txt": "# c\n" + sourced("a"), "empty.yaml": "# none\n", "b.yaml": "kind: [\n"})

	t.Run("the file as given", func(t *testing.T) {
		t.Chdir(dir)

		objs, _, sources, err := ParseFile("./a.txt")

		require.NoError(t, err)
		assert.Equal(t, []Source{{File: "./a.txt", Line: 2}}, inOrder(t, objs, sources))
	})

	t.Run("read twice, two objects", func(t *testing.T) {
		first, _, one, err := ParseFile(filepath.Join(dir, "a.txt"))
		require.NoError(t, err)
		second, _, two, err := ParseFile(filepath.Join(dir, "a.txt"))
		require.NoError(t, err)

		require.Len(t, first, 1)
		require.Len(t, second, 1)
		// By pointer, as assert.Contains would compare the objects' content.
		_, known := one[second[0]]
		assert.False(t, known)
		_, known = two[first[0]]
		assert.False(t, known)
	})

	t.Run("no object", func(t *testing.T) {
		objs, _, sources, err := ParseFile(filepath.Join(dir, "empty.yaml"))

		require.NoError(t, err)
		assert.Empty(t, objs)
		assert.Empty(t, sources)
		assert.NotNil(t, sources)
	})

	t.Run("none with a file that fails", func(t *testing.T) {
		_, _, sources, err := ParseFile(filepath.Join(dir, "b.yaml"))

		require.Error(t, err)
		assert.Nil(t, sources)
	})
}
