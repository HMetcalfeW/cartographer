# Roadmap

What may come next. There are no dates or versions. What Cartographer does today is in the [README](README.md).

## Ahead

**Custom workloads.** Read an Argo Rollout, and other custom kinds with a pod template, the way a Deployment is read. Today a Service does not link to a Rollout, and `check --images` does not read its containers.

**Custom resources from a cluster.** `--cluster` does not read custom resources today. The idea is to find and list the kinds that a `--refs` file names, so that you do not have to export them first.

**kubectl plugin.** Publish Cartographer in the krew index, so that it can be installed and run as `kubectl cartographer`.

**Pictures without Graphviz.** PNG and SVG need Graphviz today. A renderer inside the binary would remove that need. Its size and license costs are not known yet, so Cartographer keeps using Graphviz for now.

## Not planned

**An interactive web viewer.** Other tools already do this well.

**An MCP server.** Programs and agents can run the commands and read the JSON.

**A GitHub Action, a pre-commit hook, Nix or aqua packages.** The README shows how to comment on a pull request with an existing action.

**Kubernetes icons in pictures.** The kind written above the name gives most of the benefit.

**Built-in Kustomize or Helm.** Pipe the output of `kustomize build` or `helm template` into Cartographer.

**More live cluster features**, apart from fixes and the item above.

**Other export formats** (draw.io, D2, Cypher), view filters, and links guessed from DNS names.
