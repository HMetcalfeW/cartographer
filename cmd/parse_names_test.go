package cmd

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	booleanNamespace = `
apiVersion: v1
kind: Secret
metadata: {name: db-creds, namespace: y}
`
	numberName = `
apiVersion: v1
kind: Secret
metadata: {name: 271828}
`
)

func TestAnalyzeCommand_NameThatIsNotAString(t *testing.T) {
	const (
		namespaceError = "Secret has a metadata.namespace that is not a string; quote it\n"
		nameError      = "Secret has a metadata.name that is not a string; quote it\n"
		parseFailed    = "Error: failed to parse YAML content: "
	)
	file := writeTestInput(t, booleanNamespace)
	list := "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: Secret, metadata: {name: 271828}}\n"

	tests := []struct {
		name  string
		stdin string
		path  string
		want  string
	}{
		{name: "namespace on stdin", stdin: booleanNamespace, path: "-", want: parseFailed + "stdin: document 1: " + namespaceError},
		{name: "name on stdin", stdin: numberName, path: "-", want: parseFailed + "stdin: document 1: " + nameError},
		{name: "a file", path: file, want: parseFailed + file + ": document 1: " + namespaceError},
		{name: "a list item", stdin: list, path: "-", want: parseFailed + "stdin: document 1: List item 1: " + nameError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, tt.stdin, "analyze", tt.path)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Equal(t, tt.want, stderr)
		})
	}
}

// In a folder the document is skipped with a warning, as one without a name is.
func TestAnalyzeCommand_NameThatIsNotAString_Directory(t *testing.T) {
	t.Run("beside a good one", func(t *testing.T) {
		dir := writeDir(t, map[string]string{"app.yaml": multiResourceYAML, "bad.yaml": booleanNamespace})

		code, stdout, stderr := run(t, "", "analyze", dir)

		assert.Equal(t, exitOK, code)
		assert.Contains(t, stdout, "Deployment/web")
		assert.Equal(t, "warning: "+filepath.Join(dir, "bad.yaml")+
			": document 1: Secret has a metadata.namespace that is not a string; quote it\n", stderr)
	})

	t.Run("alone", func(t *testing.T) {
		dir := writeDir(t, map[string]string{"bad.yaml": numberName})

		code, stdout, stderr := run(t, "", "analyze", dir)

		assert.Equal(t, exitError, code)
		assert.Empty(t, stdout)
		assert.Equal(t, "warning: "+filepath.Join(dir, "bad.yaml")+
			": document 1: Secret has a metadata.name that is not a string; quote it\n"+
			"Error: no Kubernetes objects found under "+dir+"\n", stderr)
	})
}

func TestAnalyzeCommand_QuotedNamespace_EveryFormat(t *testing.T) {
	const quoted = `
apiVersion: v1
kind: Secret
metadata: {name: "271828", namespace: "y"}
---
apiVersion: v1
kind: Pod
metadata: {name: web, namespace: "y"}
spec:
  containers:
    - name: c
      image: i:1
      envFrom: [{secretRef: {name: "271828"}}]
`
	assertEveryFormat(t, quoted,
		resources{present: []string{"y/Secret/271828", "y/Pod/web"}, absent: []string{"default/"}},
		resources{present: []string{"Secret/271828", "Pod/web"}, absent: []string{"default/"}},
	)
}
