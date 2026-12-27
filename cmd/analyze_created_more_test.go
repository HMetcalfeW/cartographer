package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	sealedSecretYAML = `
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata: {name: db}
spec: {encryptedData: {password: AgB}}
`
	sealedSecretReader = `
apiVersion: v1
kind: Pod
metadata: {name: api}
spec: {containers: [{name: c, image: "n:1", envFrom: [{secretRef: {name: db}}]}]}
`
	claimTemplateSet = `
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: pg}
spec:
  volumeClaimTemplates: [{metadata: {name: data}}]
  template: {spec: {containers: [{name: c, image: "pg:1"}]}}
`
	claimTemplateReader = `
apiVersion: v1
kind: Pod
metadata: {name: backup}
spec:
  containers: [{name: c, image: "b:1"}]
  volumes: [{name: v, persistentVolumeClaim: {claimName: data-pg-0}}]
`
	acmeIngress = `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: shop, annotations: {kubernetes.io/tls-acme: "true"}}
spec: {tls: [{hosts: [a.example.com], secretName: shop-tls}]}
`
)

// createdCase is a maker and the object that reads what it makes.
type createdCase struct {
	name, maker, reader string
	// makerID, readerID and madeID are the IDs without the "default/" before
	// them, which is all that a single namespace shows.
	makerID, readerID, madeID string
	// links counts the arrows of the flowchart, which labels none of them.
	links int
}

func createdCases() []createdCase {
	return []createdCase{
		{
			name: "SealedSecret", maker: sealedSecretYAML, reader: sealedSecretReader,
			makerID: "SealedSecret.bitnami.com/db", readerID: "Pod/api", madeID: "Secret/db",
			links: 2,
		},
		{
			name: "claim template", maker: claimTemplateSet, reader: claimTemplateReader,
			makerID: "StatefulSet/pg", readerID: "Pod/backup", madeID: "PersistentVolumeClaim/data-pg-0",
			links: 2,
		},
		// The Ingress is its own reader.
		{
			name: "tls-acme", maker: acmeIngress,
			makerID: "Ingress/shop", readerID: "Ingress/shop", madeID: "Secret/shop-tls",
			links: 1,
		},
		{
			name: "tls-acme as 1", maker: strings.Replace(acmeIngress, `"true"`, `"1"`, 1),
			makerID: "Ingress/shop", readerID: "Ingress/shop", madeID: "Secret/shop-tls",
			links: 1,
		},
	}
}

func (c createdCase) yaml() string {
	if c.reader == "" {
		return c.maker
	}
	return c.maker + "---" + c.reader
}

func TestAnalyzeCommand_CreatedMore_EveryFormat(t *testing.T) {
	for _, tt := range createdCases() {
		t.Run(tt.name, func(t *testing.T) {
			// DOT, Mermaid and SVG may leave out the group of the maker, so the
			// links below name it.
			named := []string{tt.readerID, tt.madeID}
			ids := resources{present: []string{"default/" + tt.makerID, "default/" + tt.madeID}}
			assertEveryFormat(t, tt.yaml(), ids, resources{present: named})

			t.Run("tree", func(t *testing.T) {
				code, stdout, stderr := run(t, tt.yaml(), "analyze")

				require.Equal(t, exitOK, code, stderr)
				assert.Contains(t, stdout, tt.madeID+" (created)")
				assert.Contains(t, stdout, "creates")
				assert.NotContains(t, stdout, "not in input")
			})

			t.Run("JSON link", func(t *testing.T) {
				var doc dependency.JSONGraph
				require.NoError(t, json.Unmarshal(analyze(t, tt.yaml(), "json", false), &doc))

				assert.Contains(t, doc.Edges, dependency.JSONEdge{
					From: "default/" + tt.makerID, To: "default/" + tt.madeID, Reason: "creates",
				})
			})

			t.Run("DOT link", func(t *testing.T) {
				assert.Contains(t, string(analyze(t, tt.yaml(), "dot", false)),
					`"default/`+tt.makerID+`" -> "default/`+tt.madeID+`" [tooltip="creates`)
			})

			t.Run("Mermaid links", func(t *testing.T) {
				assert.Equal(t, tt.links, strings.Count(string(analyze(t, tt.yaml(), "mermaid", false)), " --> "))
			})

			t.Run("SVG link", func(t *testing.T) {
				assert.Contains(t, string(analyze(t, tt.yaml(), "svg", false)), `xlink:title="creates`)
			})

			t.Run("why", func(t *testing.T) {
				code, stdout, stderr := run(t, tt.yaml(), "why", tt.madeID)

				require.Equal(t, exitOK, code, stderr)
				assert.Contains(t, stdout, tt.madeID+" (created)")
				assert.Contains(t, stdout, tt.makerID)
			})
		})
	}
}

// A PNG has no text, so the image with the maker is told from the one without.
// That of an Ingress with tls-acme draws the same link either way.
func TestAnalyzeCommand_CreatedMore_PNG(t *testing.T) {
	const other = "---\napiVersion: v1\nkind: Pod\nmetadata: {name: p}\nspec: {serviceAccountName: sa}\n"
	tests := []struct{ name, with, without string }{
		{
			"SealedSecret", sealedSecretYAML,
			"apiVersion: example.com/v1\nkind: SealedSecret\nmetadata: {name: db}\n",
		},
		{
			"claim template", claimTemplateSet + "---" + claimTemplateReader,
			"apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: pg}\n---" + claimTemplateReader,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.NotEqual(t, analyze(t, tt.without+other, "png", false), analyze(t, tt.with+other, "png", false))
		})
	}
}

// A new maker is a link that diff shows.
func TestAnalyzeCommand_CreatedMore_Diff(t *testing.T) {
	tests := []struct{ name, before, after, link string }{
		{
			"SealedSecret", sealedSecretReader, sealedSecretYAML + "---" + sealedSecretReader,
			"default/SealedSecret.bitnami.com/db -> default/Secret/db (creates)",
		},
		{
			"claim template", claimTemplateReader, claimTemplateSet + "---" + claimTemplateReader,
			"default/StatefulSet/pg -> default/PersistentVolumeClaim/data-pg-0 (creates)",
		},
		{
			"tls-acme",
			"apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata: {name: shop}\n" +
				"spec: {tls: [{hosts: [a.example.com], secretName: shop-tls}]}\n",
			acmeIngress, "default/Ingress/shop -> default/Secret/shop-tls (creates)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, after := writeTestInput(t, tt.before), writeTestInput(t, tt.after)

			for _, format := range []string{"text", "json", "markdown"} {
				t.Run(format, func(t *testing.T) {
					code, stdout, stderr := run(t, "", "diff", before, after, "-o", format)

					require.Equal(t, exitFound, code, stderr)
					switch format {
					case "text":
						assert.Contains(t, stdout, "+ link "+tt.link+"\n")
					case "json":
						assert.Contains(t, stdout, `"creates"`)
					case "markdown":
						assert.Contains(t, stdout, `--> |"creates"|`)
					}
				})
			}
		})
	}
}
