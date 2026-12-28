# Roadmap

What may come next. There are no dates or versions. What Cartographer does today is in the [README](README.md).

## Ahead

**krew index.** A binary named `kubectl-cartographer` already runs as `kubectl cartographer`, and the krew manifest is in the repository. Publishing it in the krew index is left, so that krew can install and update it.

**Pictures without Graphviz.** PNG and SVG need Graphviz today. A renderer inside the binary would remove that need. Its size and license costs are not known yet, so Cartographer keeps using Graphviz for now.

## Not planned

**An interactive web viewer.** Other tools already do this well.

**An MCP server.** Programs and agents can run the commands and read the JSON.

**A GitHub Action, a pre-commit hook, Nix or aqua packages.** The README shows how to comment on a pull request with an existing action.

**Kubernetes icons in pictures.** The kind written above the name gives most of the benefit.

**Built-in Kustomize or Helm.** Pipe the output of `kustomize build` or `helm template` into Cartographer.

**More live cluster features**, apart from fixes.

**Other export formats** (draw.io, D2, Cypher), view filters, and links guessed from DNS names.
