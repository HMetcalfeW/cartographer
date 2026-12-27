package cmd

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	imagesSpaced = `
apiVersion: v1
kind: Pod
metadata: {name: p, namespace: shop}
spec:
  containers:
    - {name: a, image: "nginx:latest "}
    - {name: b, image: "nginx:1.27 "}
`
	imagesChain = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec: {template: {spec: {containers: [{name: c, image: app}]}}}
---
apiVersion: apps/v1
kind: ReplicaSet
metadata: {name: web-1, namespace: shop, ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web, uid: u}]}
spec: {template: {spec: {containers: [{name: c, image: app}]}}}
---
apiVersion: v1
kind: Pod
metadata: {name: web-1-x, namespace: shop, ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: web-1, uid: u}]}
spec: {containers: [{name: c, image: app}]}
`
	imagesLoop = `
apiVersion: apps/v1
kind: ReplicaSet
metadata: {name: r, namespace: shop, ownerReferences: [{apiVersion: example.com/v1, kind: Pod, name: p, uid: u}]}
spec: {template: {spec: {containers: [{name: c, image: app}]}}}
---
apiVersion: example.com/v1
kind: Pod
metadata: {name: p, namespace: shop, ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: r, uid: u}]}
spec: {containers: [{name: c, image: app}]}
`
	imagesController = `
apiVersion: v1
kind: ReplicationController
metadata: {name: web, namespace: shop}
spec: {template: {spec: {containers: [{name: c, image: app}]}}}
---
apiVersion: v1
kind: Pod
metadata: {name: web-x, namespace: shop, ownerReferences: [{apiVersion: v1, kind: ReplicationController, name: web, uid: u}]}
spec: {containers: [{name: c, image: app}]}
`
	imagesConfig = `
apiVersion: apps.openshift.io/v1
kind: DeploymentConfig
metadata: {name: web, namespace: shop}
spec: {template: {spec: {containers: [{name: c, image: app}]}}}
`
	imagesRevisionOwner = "  ownerReferences: [{apiVersion: apps.openshift.io/v1, kind: DeploymentConfig, " +
		"name: web, uid: u}]\n"
	imagesRevision = `---
apiVersion: v1
kind: ReplicationController
metadata:
  name: web-1
  namespace: shop
` + imagesRevisionOwner + `spec: {template: {spec: {containers: [{name: c, image: app}]}}}
`
	imageConfig     = "shop/DeploymentConfig.apps.openshift.io/web -> app (unpinnedImage)"
	imageRevision   = "shop/ReplicationController/web-1 -> app (unpinnedImage)"
	imageSidecar    = "shop/ReplicationController/web-1 -> other (unpinnedImage)"
	imageController = "shop/ReplicationController/web -> app (unpinnedImage)"
	imagePod        = "shop/Pod/web-x -> other (unpinnedImage)"
	imageSpaced     = "shop/Pod/p -> nginx:latest  (unpinnedImage)"
	imageChain      = "shop/Deployment/web -> app (unpinnedImage)"
	imageLoopOwner  = "shop/Pod.example.com/p -> app (unpinnedImage)"
)

// assertImagesGitHub asserts what "check --images -o github" writes for stdin.
func assertImagesGitHub(t *testing.T, stdin, report string, args ...string) {
	t.Helper()
	t.Run(formatGitHub, func(t *testing.T) {
		code, stdout, stderr := run(t, stdin, append([]string{"check", "--images", "-o", formatGitHub}, args...)...)

		assert.Equal(t, exitFound, code, stderr)
		assert.Empty(t, stderr)
		assert.Equal(t, report, stdout)
	})
}

func TestCheckCommand_ImagesWhiteSpace(t *testing.T) {
	assertImages(t, imagesSpaced,
		"WARN shop/Pod/p -> nginx:latest : image has no fixed tag or digest\n  at stdin:2\n"+
			"0 broken references; 1 unpinned image\n",
		wantReport{found: []string{imageSpaced}})

	assertImagesGitHub(t, imagesSpaced,
		"::warning title=cartographer::shop/Pod/p -> nginx:latest : image has no fixed tag or digest; at stdin:2\n"+
			"0 broken references; 1 unpinned image\n")
}

func TestCheckCommand_ImagesReplicationController(t *testing.T) {
	const warn = "shop/ReplicationController/web -> app: image has no fixed tag or digest"

	// The default excludes the Pod, which is then neither reported nor skipped.
	for name, args := range map[string][]string{"by default": nil, "with nothing excluded": {"--exclude", ""}} {
		t.Run(name, func(t *testing.T) {
			assertImages(t, imagesController,
				"WARN "+warn+"\n  at stdin:2\n0 broken references; 1 unpinned image\n",
				wantReport{found: []string{imageController}}, args...)

			assertImagesGitHub(t, imagesController,
				"::warning title=cartographer::"+warn+"; at stdin:2\n0 broken references; 1 unpinned image\n",
				args...)
		})
	}

	t.Run("a Pod with another image", func(t *testing.T) {
		const own = "shop/Pod/web-x -> other: image has no fixed tag or digest"
		input := strings.Replace(imagesController, "\nspec: {containers: [{name: c, image: app}]}",
			"\nspec: {containers: [{name: c, image: other}]}", 1)

		assertImages(t, input,
			"WARN "+own+"\n  at stdin:7\nWARN "+warn+"\n  at stdin:2\n0 broken references; 2 unpinned images\n",
			wantReport{found: []string{imagePod, imageController}}, "--exclude", "")

		assertImagesGitHub(t, input,
			"::warning title=cartographer::"+own+"; at stdin:7\n::warning title=cartographer::"+warn+"; at stdin:2\n"+
				"0 broken references; 2 unpinned images\n",
			"--exclude", "")
	})
}

func TestCheckCommand_ImagesDeploymentConfig(t *testing.T) {
	const (
		unpinned = ": image has no fixed tag or digest"
		config   = "shop/DeploymentConfig.apps.openshift.io/web -> app" + unpinned
		revision = "shop/ReplicationController/web-1 -> app" + unpinned
		sidecar  = "shop/ReplicationController/web-1 -> other" + unpinned
	)
	// finding is one warning and the line of the object that it is about.
	type finding struct {
		warn string
		line int
	}
	tests := []struct {
		name     string
		input    string
		ids      []string
		findings []finding
	}{
		{
			name:     "it owns a ReplicationController",
			input:    imagesConfig + imagesRevision,
			ids:      []string{imageConfig},
			findings: []finding{{config, 2}},
		},
		{
			name:     "nothing owns the ReplicationController",
			input:    imagesConfig + strings.Replace(imagesRevision, imagesRevisionOwner, "", 1),
			ids:      []string{imageConfig, imageRevision},
			findings: []finding{{config, 2}, {revision, 7}},
		},
		{
			name:     "the owner is not in the input",
			input:    imagesRevision,
			ids:      []string{imageRevision},
			findings: []finding{{revision, 2}},
		},
		{
			name:     "the ReplicationController has a second image",
			input:    imagesConfig + strings.Replace(imagesRevision, "image: app}", "image: app}, {name: d, image: other}", 1),
			ids:      []string{imageConfig, imageSidecar},
			findings: []finding{{config, 2}, {sidecar, 7}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var text, github strings.Builder
			for _, f := range tt.findings {
				fmt.Fprintf(&text, "WARN %s\n  at stdin:%d\n", f.warn, f.line)
				fmt.Fprintf(&github, "::warning title=cartographer::%s; at stdin:%d\n", f.warn, f.line)
			}
			summary := "0 broken references; 1 unpinned image\n"
			if len(tt.findings) > 1 {
				summary = "0 broken references; 2 unpinned images\n"
			}

			assertImages(t, tt.input, text.String()+summary, wantReport{found: tt.ids})

			assertImagesGitHub(t, tt.input, github.String()+summary)
		})
	}
}

func TestCheckCommand_ImagesExcludedOwner(t *testing.T) {
	const warn = "shop/Deployment/web -> app: image has no fixed tag or digest"

	assertImages(t, imagesChain,
		"WARN "+warn+"\n  at stdin:2\n0 broken references; 1 unpinned image\n",
		wantReport{found: []string{imageChain}}, "--exclude", "ReplicaSet")

	assertImagesGitHub(t, imagesChain,
		"::warning title=cartographer::"+warn+"; at stdin:2\n0 broken references; 1 unpinned image\n",
		"--exclude", "ReplicaSet")
}

func TestCheckCommand_ImagesOwnerLoop(t *testing.T) {
	const warn = "shop/Pod.example.com/p -> app: image has no fixed tag or digest"

	assertImages(t, imagesLoop,
		"WARN "+warn+"\n  at stdin:7\n0 broken references; 1 unpinned image\n",
		wantReport{found: []string{imageLoopOwner}}, "--exclude", "")

	assertImagesGitHub(t, imagesLoop,
		"::warning title=cartographer::"+warn+"; at stdin:7\n0 broken references; 1 unpinned image\n",
		"--exclude", "")
}

func TestCheckCommand_ImagesBaselinedCopy(t *testing.T) {
	// A DeploymentConfig and its ReplicationController, with the same broken
	// probe and the same image.
	const pod = `spec: {template: {spec: {containers: [{name: c, image: app, ports: [{name: http, containerPort: 80}],
  livenessProbe: {httpGet: {port: nope}}}]}}}
`
	config := `apiVersion: apps.openshift.io/v1
kind: DeploymentConfig
metadata: {name: web, namespace: shop}
` + pod
	revision := `---
apiVersion: v1
kind: ReplicationController
metadata:
  name: web-1
  namespace: shop
` + imagesRevisionOwner + pod
	const (
		dc = "shop/DeploymentConfig.apps.openshift.io/web"
		rc = "shop/ReplicationController/web-1"
		// What a release without copies of images wrote: both of each.
		both = `{"schemaVersion": 1, "findings": [
{"from": "` + dc + `", "to": "` + dc + `", "reason": "livenessProbe", "port": "nope"},
{"from": "` + rc + `", "to": "` + rc + `", "reason": "livenessProbe", "port": "nope"},
{"from": "` + dc + `", "to": "app", "reason": "unpinnedImage"},
{"from": "` + rc + `", "to": "app", "reason": "unpinnedImage"}], "skipped": []}`
	)
	baselined := wantReport{skipped: []string{
		dc + " -> " + dc + " (livenessProbe) baselined",
		rc + " -> " + rc + " (livenessProbe) baselined",
		dc + " -> app (unpinnedImage) baselined",
		rc + " -> app (unpinnedImage) baselined",
	}}

	t.Run("a refresh keeps the entries of the copies", func(t *testing.T) {
		input := writeTestInput(t, config+revision)
		file := tempFile(t, "baseline-*.json", both)

		for range 2 {
			code, stdout, stderr := run(t, "", "check", input, "--images", "--baseline", file, "-o", "json", "--out", file)

			require.Equal(t, exitOK, code, stderr)
			assert.Empty(t, stdout)
			assert.Empty(t, stderr)
			data, err := os.ReadFile(file)
			require.NoError(t, err)
			assertJSONReport(t, data, baselined)
		}

		for _, format := range []string{formatText, formatGitHub} {
			code, stdout, stderr := run(t, "", "check", input, "--images", "--baseline", file, "-o", format)

			require.Equal(t, exitOK, code, stderr)
			assert.Equal(t, "0 broken references; 4 skipped (4 baselined)\n", stdout)
		}
	})

	t.Run("a baseline written without the controller is refreshed", func(t *testing.T) {
		input := writeTestInput(t, config+revision)
		file := writeBaseline(t, config+revision, "--images", "--exclude", "DeploymentConfig")

		code, _, stderr := run(t, "", "check", input, "--images", "--baseline", file, "-o", "json", "--out", file)

		require.Equal(t, exitFound, code, stderr)
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		assertJSONReport(t, data, wantReport{
			found: []string{dc + " -> " + dc + " (livenessProbe)", dc + " -> app (unpinnedImage)"},
			skipped: []string{
				rc + " -> " + rc + " (livenessProbe) baselined",
				rc + " -> app (unpinnedImage) baselined",
			},
		})
	})

	t.Run("an entry for an image that the copy no longer has is not kept", func(t *testing.T) {
		pinned := strings.Replace(revision, "image: app,", "image: app:1,", 1)
		input := writeTestInput(t, config+pinned)
		file := tempFile(t, "baseline-*.json", both)

		assertCheckError(t, "", fmt.Sprintf("--out %q is the baseline, and this run would drop 1 of its 4 entries", file),
			input, "--images", "--baseline", file, "-o", "json", "--out", file)
		assertContent(t, file, both)
	})
}
