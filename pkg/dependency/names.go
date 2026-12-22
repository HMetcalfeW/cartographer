package dependency

// displayNames returns how DOT, Mermaid and the tree write each node. A
// namespace that all the namespaced nodes share says nothing, so it is left out
// then.
func displayNames(nodes []Node) map[Ref]string {
	namespaces := make(map[string]bool)
	for _, n := range nodes {
		if n.Namespace != "" {
			namespaces[n.Namespace] = true
		}
	}

	names := make(map[Ref]string, len(nodes))
	for _, n := range nodes {
		shown := n.Ref
		if len(namespaces) == 1 {
			shown.Namespace = ""
		}
		names[n.Ref] = shown.ID()
	}
	return names
}
