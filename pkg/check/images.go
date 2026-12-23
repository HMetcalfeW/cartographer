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
	// reasonOwner is how the graph names a link from an owner to what it owns.
	reasonOwner = "ownerRef"
)

var (
	// makers holds, for each kind that a built-in controller makes from a pod
	// template, the kinds of that controller. No kind makes itself, not even
	// through another, so a chain of owners always ends.
	makers = map[string][]string{
		"Job":        {"CronJob"},
		"ReplicaSet": {"Deployment"},
		"Pod":        {"DaemonSet", "Job", "ReplicaSet", "StatefulSet"},
	}
	// customMade holds the kinds that the operator of a custom workload, such as
	// an Argo Rollout, makes from its pod template.
	customMade = []schema.GroupKind{{Group: "apps", Kind: "ReplicaSet"}, {Kind: "Pod"}}
)

// checkImages adds to report the images that have no fixed tag or digest, one
// for each object and image, without those of copiedImages. It marks each in matched, so that its baseline
// entry is not reported as out of date.
func (c *checker) checkImages(g *dependency.Graph, report *Report, matched map[Finding]bool) {
	images := make(map[dependency.Ref][]string)
	for _, n := range g.Nodes {
		images[n.Ref] = unpinnedImages(g.Objects(n.Ref))
	}
	copied := c.copiedImages(g, images)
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
// CronJob's can be changed. An excluded controller has no finding to repeat.
func (c *checker) copiedImages(g *dependency.Graph, images map[dependency.Ref][]string) map[Finding]bool {
	copied := make(map[Finding]bool)
	for _, e := range g.Edges {
		owns := slices.ContainsFunc(e.Reasons, func(r dependency.Reason) bool { return r.Name == reasonOwner })
		if !owns || !makes(e.From, e.To) || c.excluded(e.From) {
			continue
		}
		for _, image := range images[e.From] {
			copied[imageFinding(e.To, image)] = true
		}
	}
	return copied
}

// makes reports whether from is of a kind that makes to from its pod template.
func makes(from, to dependency.Ref) bool {
	custom := !slices.Contains(workloadGroups, from.Group)
	return slices.Contains(makers[to.Kind], from.Kind) || custom && slices.Contains(customMade, to.GroupKind)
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
	// Build has already warned about a pod spec that cannot be reached.
	spec, _ := dependency.PodSpec(obj)
	fields, _ := spec.(map[string]any)

	var images []string
	for _, list := range []string{"containers", "initContainers"} {
		containers, _ := fields[list].([]any)
		for _, c := range containers {
			container, _ := c.(map[string]any)
			if image, ok := container["image"].(string); ok {
				images = append(images, image)
			}
		}
	}
	return images
}

// unpinned reports whether image has no digest and either no tag or the tag
// "latest". An empty string is no image.
func unpinned(image string) bool {
	if image == "" || strings.Contains(image, "@") {
		return false
	}
	// Only in the last part, because a registry may have a port.
	_, tag, _ := strings.Cut(image[strings.LastIndex(image, "/")+1:], ":")
	return tag == "" || tag == "latest"
}
