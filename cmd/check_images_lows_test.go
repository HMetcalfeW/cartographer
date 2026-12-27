package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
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
