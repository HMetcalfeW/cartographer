package check

import (
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	reasonUnpinnedImage = "unpinnedImage"
)

var (
	cronJobKind     = schema.GroupKind{Group: "batch", Kind: "CronJob"}
	daemonSetKind   = schema.GroupKind{Group: "apps", Kind: "DaemonSet"}
	deploymentKind  = schema.GroupKind{Group: "apps", Kind: "Deployment"}
	jobKind         = schema.GroupKind{Group: "batch", Kind: "Job"}
	podKind         = schema.GroupKind{Kind: "Pod"}
	replicaSetKind  = schema.GroupKind{Group: "apps", Kind: "ReplicaSet"}
	rcKind          = schema.GroupKind{Kind: "ReplicationController"}
	statefulSetKind = schema.GroupKind{Group: "apps", Kind: "StatefulSet"}

	// makers holds, for each kind that a built-in controller makes from a pod
	// template, the kinds of that controller. No kind makes itself, not even
	// through another, so a chain of owners always ends.
	makers = map[schema.GroupKind][]schema.GroupKind{
		jobKind:        {cronJobKind},
		replicaSetKind: {deploymentKind},
		podKind:        {daemonSetKind, jobKind, rcKind, replicaSetKind, statefulSetKind},
	}
	// customMade holds the kinds that the operator of a custom workload, such as
	// an Argo Rollout or an OpenShift DeploymentConfig, makes from its pod
	// template.
	customMade = []schema.GroupKind{rcKind, replicaSetKind, podKind}
)

// checkImages adds to report the images that have no fixed tag or digest, one
// for each object and image, without those of copiedImages. It marks each in matched, so that its baseline
// entry is not reported as out of date.
func (c *checker) checkImages(g *dependency.Graph, report *Report, matched map[Finding]bool) {
	images := make(map[dependency.Ref][]string)
	for _, n := range g.Nodes {
		images[n.Ref] = unpinnedImages(g.Objects(n.Ref))
	}
	copied := c.copiedImages(images)
	for _, n := range g.Nodes {
		for _, image := range images[n.Ref] {
			f := imageFinding(n.Ref, image)
			if copied[f] {
				continue
			}
			matched[f] = true
			report.add(f, c.imageEscape(n.Ref, f))
		}
	}
}

// copiedImages returns what would repeat a finding of the controller that made
// an object: a CronJob gives its image to each of its Jobs, and only the
// CronJob's can be changed.
func (c *checker) copiedImages(images map[dependency.Ref][]string) map[Finding]bool {
	copied := make(map[Finding]bool)
	for made := range c.owners {
		for _, image := range images[made] {
			if c.givenByController(images, made, image) {
				copied[imageFinding(made, image)] = true
			}
		}
	}
	return copied
}

// givenByController reports whether a controller of r that is not excluded has
// image. An excluded one has no finding to repeat, but if it has the image it
// may have it from its own controller, which is asked in its place.
func (c *checker) givenByController(images map[dependency.Ref][]string, r dependency.Ref, image string) bool {
	return slices.ContainsFunc(c.owners[r], func(owner dependency.Ref) bool {
		return makes(owner, r) && slices.Contains(images[owner], image) &&
			(!c.excluded(owner) || c.givenByController(images, owner, image))
	})
}

// makes reports whether from is of a kind that makes to from its pod template.
func makes(from, to dependency.Ref) bool {
	maker, made := currentKind(from.GroupKind), currentKind(to.GroupKind)
	custom := !slices.Contains(workloadGroups, maker.Group)
	return slices.Contains(makers[made], maker) || custom && slices.Contains(customMade, made)
}

// currentKind gives a kind of the removed group "extensions" the group that
// serves it now.
func currentKind(gk schema.GroupKind) schema.GroupKind {
	if gk.Group == "extensions" {
		gk.Group = "apps"
	}
	return gk
}

func imageFinding(from dependency.Ref, image string) Finding {
	return Finding{From: from.ID(), To: image, Reason: reasonUnpinnedImage}
}

// imageEscape is escape for an image. The other escapes are about an object
// that the input lacks.
func (c *checker) imageEscape(from dependency.Ref, f Finding) string {
	switch {
	case c.excluded(from):
		return whyExcluded
	case c.baseline[f]:
		return whyBaselined
	}
	return ""
}

// unpinnedImages returns the unpinned images of objs, sorted and each once.
func unpinnedImages(objs []*unstructured.Unstructured) []string {
	var images []string
	for _, obj := range objs {
		images = append(images, containerImages(obj)...)
	}
	images = slices.DeleteFunc(images, func(image string) bool { return !unpinned(image) })
	slices.Sort(images)
	return slices.Compact(images)
}

// containerImages returns the images of obj's containers and init containers.
func containerImages(obj *unstructured.Unstructured) []string {
	var images []string
	for _, container := range containersOf(podSpec(obj), "containers", "initContainers") {
		if image, ok := container["image"].(string); ok {
			images = append(images, image)
		}
	}
	return images
}

// unpinned reports whether image has no digest and either no tag or the tag
// "latest". White space around it is no part of the tag. An empty string is no
// image.
func unpinned(image string) bool {
	if image == "" || strings.Contains(image, "@") {
		return false
	}
	name := strings.TrimSpace(image)
	// Only in the last part, because a registry may have a port.
	_, tag, _ := strings.Cut(name[strings.LastIndex(name, "/")+1:], ":")
	return tag == "" || tag == "latest"
}
