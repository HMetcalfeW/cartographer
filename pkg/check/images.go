package check

import (
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	reasonUnpinnedImage = "unpinnedImage"
	// reasonOwner is how the graph names a link from an owner to what it owns.
	reasonOwner = "ownerRef"
)

// checkImages adds to report the images that have no fixed tag or digest, one
// for each object and image, without those of copiedImages. It marks each in matched, so that its baseline
// entry is not reported as out of date.
func (c *checker) checkImages(g *dependency.Graph, report *Report, matched map[Finding]bool) {
	images := make(map[dependency.Ref][]string)
	for _, n := range g.Nodes {
		if obj := g.Object(n.Ref); obj != nil {
			images[n.Ref] = unpinnedImages(obj)
		}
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

// copiedImages returns what would repeat a finding of an owner. A controller
// such as a CronJob gives its image to every object that it makes, and only the
// controller's can be changed. An excluded owner has no finding to repeat.
func (c *checker) copiedImages(g *dependency.Graph, images map[dependency.Ref][]string) map[Finding]bool {
	copied := make(map[Finding]bool)
	for _, e := range g.Edges {
		owns := slices.ContainsFunc(e.Reasons, func(r dependency.Reason) bool { return r.Name == reasonOwner })
		if !owns || c.excluded(e.From) {
			continue
		}
		for _, image := range images[e.From] {
			copied[imageFinding(e.To, image)] = true
		}
	}
	return copied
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

// unpinnedImages returns the unpinned images of obj's containers and init
// containers, sorted and each once.
func unpinnedImages(obj *unstructured.Unstructured) []string {
	// Build has already warned about a pod spec that cannot be reached.
	spec, _ := dependency.PodSpec(obj)
	fields, _ := spec.(map[string]any)

	var images []string
	for _, list := range []string{"containers", "initContainers"} {
		containers, _ := fields[list].([]any)
		for _, c := range containers {
			container, _ := c.(map[string]any)
			if image, _ := container["image"].(string); unpinned(image) {
				images = append(images, image)
			}
		}
	}
	slices.Sort(images)
	return slices.Compact(images)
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
