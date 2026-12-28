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
// for each object and image, without those of copiedImages that the baseline
// does not list. It marks each that it adds in matched, so that its baseline
// entry is not reported as out of date.
func (c *checker) checkImages(g *dependency.Graph, report *Report, matched map[Finding]bool) {
	images := make(map[dependency.Ref][]string)
	for _, n := range g.Nodes {
		images[n.Ref] = c.unpinnedImages(g.Objects(n.Ref))
	}
	copied := c.copiedImages(images)
	for _, n := range g.Nodes {
		for _, image := range images[n.Ref] {
			f := imageFinding(n.Ref, image)
			// A listed copy stays listed, as other copies do: a report written
			// over the baseline would else drop its entry.
			if copied[f] && !c.baseline[f] {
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
			has := func(owner dependency.Ref) bool { return slices.Contains(images[owner], image) }
			if c.givenByController(made, has) {
				copied[imageFinding(made, image)] = true
			}
		}
	}
	return copied
}

// givenByController reports whether a controller of r that is not excluded has
// what has asks for. An excluded one has no finding to repeat, but if it has it,
// it may have it from its own controller, which is asked in its place.
func (c *checker) givenByController(r dependency.Ref, has func(dependency.Ref) bool) bool {
	return slices.ContainsFunc(c.owners[r], func(owner dependency.Ref) bool {
		return makes(owner, r) && has(owner) && (!c.excluded(owner) || c.givenByController(owner, has))
	})
}

// makes reports whether from is of a kind that makes to from its pod template.
func makes(from, to dependency.Ref) bool {
	maker, made := currentKind(from.GroupKind), currentKind(to.GroupKind)
	return slices.Contains(makers[made], maker) || isCustom(maker) && slices.Contains(customMade, made)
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
	// With a tag, or a placeholder before the last "/", the fault is not in what
	// is filled in later.
	case c.filledLater(c.untaggedName(f.To)):
		return whyPlaceholder
	case c.baseline[f]:
		return whyBaselined
	}
	return ""
}

// unpinnedImages returns the unpinned images of objs, sorted and each once.
func (c *checker) unpinnedImages(objs []*unstructured.Unstructured) []string {
	var images []string
	for _, obj := range objs {
		images = append(images, containerImages(obj)...)
	}
	images = slices.DeleteFunc(images, func(image string) bool { return !c.unpinned(image) })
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
func (c *checker) unpinned(image string) bool {
	if image == "" || strings.Contains(c.splittable(image), "@") {
		return false
	}
	_, tag := c.lastPart(image)
	return tag == "" || tag == "latest"
}

// untaggedName returns the name in the last part of image, and "" when it has a
// tag.
func (c *checker) untaggedName(image string) string {
	name, tag := c.lastPart(image)
	if tag != "" {
		return ""
	}
	return name
}

// lastPart splits what follows the last "/" of image into name and tag. Only
// there, because a registry may have a port.
func (c *checker) lastPart(image string) (name, tag string) {
	image = strings.TrimSpace(image)
	split := c.splittable(image)
	start := strings.LastIndex(split, "/") + 1
	if colon := strings.Index(split[start:], ":"); colon >= 0 {
		return image[start : start+colon], image[start+colon+1:]
	}
	return image[start:], ""
}

// splittable is image as it is split into its parts, which keeps each byte in
// its place. What is written inside a "${...}" that is filled in later, such as a
// default, is not one of those parts.
func (c *checker) splittable(image string) string {
	if c.filledLater(image) {
		return maskPlaceholders(image)
	}
	return image
}
