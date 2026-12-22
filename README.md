![cart-gopher logo](assets/CartographerMain.png)

# Cartographer

Cartographer is a lightweight CLI tool written in Go that analyzes and visualizes relationships between Kubernetes resources. It ingests Kubernetes manifests—from YAML files, `helm template` output, or a live cluster—and produces dependency graphs in multiple formats (DOT, Mermaid, JSON, PNG, SVG) to help you understand and document your application's architecture.

## Features

- **Kubernetes Manifest Ingestion**  
  - Parse multi-document YAML files and convert them into structured Kubernetes objects for analysis.
  - Support for ephemeral containers, environment variable references, volume references (Secrets, ConfigMaps, PVCs), and more.

- **Helm Charts**
  - Analyze any chart by piping `helm template` output to `--input /dev/stdin`.

- **Live Cluster Mode**
  - Connect to a running Kubernetes cluster via kubeconfig and analyze deployed resources directly from the API server.
  - `--cluster` flag with optional `-A` / `--all-namespaces` for cross-namespace analysis.
  - Cluster settings (`kubeconfig`, `context`) configurable via `.cartographer.yaml`.

- **Dependency Analysis with Edge Reasons**  
  - Detect references such as:
    - **Owner References** (e.g., Deployment owned by a HelmRelease).
    - **Pod Spec References** (Secrets, ConfigMaps, PVCs, ServiceAccounts, imagePullSecrets).
    - **Label Selectors** (Service → Pod, NetworkPolicy → Pod, PodDisruptionBudget → Pod), including full `matchExpressions` support (In, NotIn, Exists, DoesNotExist).
    - **Ingress** routes (Ingress → Service → TLS Secret).
    - **HPA** scale targets (HPA → Deployment).
  - Each edge records a **reason** (e.g., `ownerRef`, `envFrom`, `selector`) to clarify how resources are connected.

- **Multiple Output Formats**
  - DOT, Mermaid, JSON, PNG, and SVG output formats.
  - Mermaid renders natively in GitHub READMEs, Notion, and Confluence.
  - PNG and SVG render directly via built-in GraphViz integration.
  - JSON output for integration with other tools and CI pipelines.
  - Diagrams draw one line per pair of resources, styled by the kind of link: solid for a reference, dashed for a selector, dotted for an owner (a thick arrow in Mermaid). SVG shows the reasons on hover.

- **Color-Coded Resource Categories**
  - Nodes are color-coded by semantic category: Workloads, Networking, Config & Storage, RBAC, Autoscaling & Policy. A resource that is not in the input has a dashed border and no color.
  - DOT/PNG/SVG output includes a legend table for easy reference.
  - Mermaid output uses `classDef` styling for category colors.
  - JSON output includes a `group` field on each node for programmatic filtering.

- **Config-Driven Filtering**
  - Exclude resources by kind or name via `.cartographer.yaml` — no extra CLI flags needed.
  - Applies to all input modes (YAML and cluster).
  - Case-insensitive kind matching (e.g., `configmap` matches `ConfigMap`).

- **Cobra CLI**
  - Built with [Cobra](https://github.com/spf13/cobra) for intuitive subcommands and flags.

- **Containerized Deployment**
  - Dockerfile for building and running Cartographer in a containerized environment.
  - Make targets for multi-platform builds (e.g., Linux, Mac ARM).

## Installation

### Prerequisites

- **Go 1.27+** (modules enabled)
- **Helm** (optional, to render charts with `helm template`)
- **Docker** (optional, for containerized builds)
- **Graphviz** (optional, required for `--output-format png` and `svg`. Install via `brew install graphviz` on macOS)

### Clone the Repository

```bash
git clone https://github.com/HMetcalfeW/cartographer.git
cd cartographer
```

### Install Dependencies
Cartographer uses Go modules. From the repository root:

```bash
make deps
```
This fetches all necessary dependencies, including:

Cobra for the CLI
Kubernetes API packages for unstructured manifest parsing

### Update Dependencies
Cartographer uses Go modules. From the repository root:

```bash
make update-deps
```
This fetches updates all dependencies to the latest version

### Usage
Cartographer offers a flexible CLI with an analyze subcommand that reads Kubernetes manifests from a file or a live cluster and processes them for dependencies. Here are a few examples:

#### Key Flags

- `--input`: Path to a Kubernetes YAML file, or `/dev/stdin` to read a pipe.
- `--cluster`: Analyze resources from a live Kubernetes cluster.
- `-A, --all-namespaces`: Fetch resources from all namespaces (requires `--cluster`).
- `--namespace`: Namespace to query with `--cluster`; with `--input`, the namespace of objects that name none (`default` if not set).
- `--output-format`: Output format — `dot` (default), `mermaid`, `json`, `png`, `svg`.
- `--output-file`: Output file path. Required for `png` and `svg` formats.
- `--config`: (Optional) Path to a configuration file for advanced settings.
- `-q, --quiet`: Print errors only.
- `-v, --verbose`: Print debug messages. Cannot be used with `--quiet`.

> **Note:** `--input` and `--cluster` are mutually exclusive — specify exactly one.

#### Version
```bash
cartographer version
```
Prints the version, commit hash, and build date.

#### 1. Analyze Kubernetes Manifests from YAML

```bash
cartographer analyze --input /path/to/manifest.yaml --output-format dot --output-file test.dot
```
Cartographer reads the YAML, parses each document into Kubernetes unstructured objects. 

#### 2. Analyze a Local Helm Chart

Render the chart with `helm template` and pipe the result to Cartographer. The release name, values, chart version and release namespace are `helm template` arguments.

```bash
helm template my-release /path/to/chart --values values.yaml \
  | cartographer analyze --input /dev/stdin --output-format dot --output-file test.dot
```

If the chart's dependencies are not downloaded yet, run `helm dependency build /path/to/chart` first, then the command above. In scripts, use `set -o pipefail` so that a failed render fails the whole pipeline.

#### 3. Analyze a Chart from a Helm Repository

`--repo` fetches the chart without adding the repository to your Helm configuration.

```bash
helm template my-release postgresql --repo https://charts.bitnami.com/bitnami --version 16.4.8 --values values.yaml \
  | cartographer analyze --input /dev/stdin --output-format dot --output-file test.dot
```

#### 4. Analyze a Chart from an OCI Registry

```bash
helm template my-db oci://registry-1.docker.io/bitnamicharts/postgresql --version 16.4.8 \
  | cartographer analyze --input /dev/stdin --output-format dot --output-file test.dot
```

#### 5. Analyze a Live Kubernetes Cluster

```bash
cartographer analyze --cluster --namespace default --output-format json
```

#### 6. Analyze All Namespaces in a Live Cluster

```bash
cartographer analyze --cluster -A --output-format dot --output-file cluster.dot
```

### Output Format Examples

#### Render a PNG directly (requires GraphViz)
```bash
helm template my-db oci://registry-1.docker.io/bitnamicharts/postgresql --version 16.4.8 \
  | cartographer analyze --input /dev/stdin --output-format png --output-file postgresql.png
```

#### Generate Mermaid (renders in GitHub READMEs, Notion, Confluence)
```bash
cartographer analyze --input manifest.yaml --output-format mermaid
```

#### Generate JSON (pipe to jq or integrate with other tools)
```bash
cartographer analyze --input manifest.yaml --output-format json | jq '.edges[] | select(.reason == "envFrom")'
```

#### Generate SVG
```bash
helm template my-release postgresql --repo https://charts.bitnami.com/bitnami --version 16.4.8 \
  | cartographer analyze --input /dev/stdin --output-format svg --output-file postgresql.svg
```

#### Generate DOT and render manually with GraphViz
```bash
helm template metallb oci://registry-1.docker.io/bitnamicharts/metallb \
  | cartographer analyze --input /dev/stdin --output-format dot --output-file bitnami-metallb.dot
dot -Tpng bitnami-metallb.dot -o bitnami-metallb.png
```

#### DOT File Visualized with GraphViz
![cart-gopher logo](assets/bitnami-metallb.png)

## Supported Resource Types

Cartographer detects dependencies across the following Kubernetes resource types:

| Resource | Dependencies Detected |
|---|---|
| Deployment, DaemonSet, StatefulSet, Job, CronJob, Pod, ReplicaSet | Secrets, ConfigMaps (including projected volume sources), PVCs, ServiceAccounts, imagePullSecrets, CSI node publish Secrets, StorageClasses (ephemeral volume claim templates), PriorityClasses, RuntimeClasses (via pod spec) |
| StatefulSet (`apps`) | Also the governing Service (via serviceName) and the StorageClasses of its volume claim templates |
| PersistentVolumeClaim | PersistentVolume (via volumeName), StorageClass, source claim (via dataSource and dataSourceRef) |
| PersistentVolume | StorageClass, PersistentVolumeClaim (via claimRef), CSI Secrets |
| ServiceAccount | imagePullSecrets, Secrets (via secrets) |
| Service | Pod/controller targets (via label selector) |
| Ingress | Backend Services, TLS Secrets |
| Ingress (`networking.k8s.io`) | Also the default backend Service, the IngressClass (via ingressClassName) and resource backends (via backend.resource) |
| Ingress (`extensions`) | Also the default backend Service (via spec.backend) |
| IngressClass | Its parameters object (via parameters) |
| Gateway (`gateway.networking.k8s.io`) | GatewayClass (via gatewayClassName), certificate Secrets (via listeners' certificateRefs), infrastructure parametersRef |
| HTTPRoute, GRPCRoute, TLSRoute, TCPRoute, UDPRoute | Parent Gateways, ListenerSets or mesh Services (via parentRefs), backend Services (via backendRefs) |
| ListenerSet | Parent Gateway (via parentRef), certificate Secrets (via listeners' certificateRefs) |
| GatewayClass | Its parameters object (via parametersRef) |
| ValidatingWebhookConfiguration, MutatingWebhookConfiguration | Webhook Services (via clientConfig.service) |
| APIService | Backing Service (via spec.service) |
| CustomResourceDefinition | Conversion webhook Service |
| ValidatingAdmissionPolicyBinding, MutatingAdmissionPolicyBinding | ValidatingAdmissionPolicy or MutatingAdmissionPolicy (via policyName) |
| NetworkPolicy | Pod/controller targets (via podSelector with matchLabels + matchExpressions) |
| PodDisruptionBudget | Pod/controller targets (via selector with matchLabels + matchExpressions) |
| HorizontalPodAutoscaler | Scale target (via scaleTargetRef), the object of an Object metric (via describedObject) |
| VerticalPodAutoscaler | Target (via targetRef) |
| RoleBinding, ClusterRoleBinding | Role/ClusterRole (via roleRef), ServiceAccounts (via subjects) |
| Any resource | Owner references (ownerRef) |

## Output Formats

| Format | Flag | Output | Notes |
|---|---|---|---|
| DOT | `--output-format dot` | stdout or file | Default. Use with GraphViz or other DOT renderers |
| Mermaid | `--output-format mermaid` | stdout or file | Renders natively in GitHub, Notion, Confluence |
| JSON | `--output-format json` | stdout or file | Structured graph with `nodes` and `edges` arrays |
| PNG | `--output-format png` | file only | Requires GraphViz installed |
| SVG | `--output-format svg` | file only | Requires GraphViz installed |

DOT, Mermaid, and JSON include only resources that take part in at least one edge; JSON `nodes` and `edges` are always arrays (empty `[]` when there is nothing to show).

### Resource IDs

| Resource | ID | Example |
|---|---|---|
| Namespaced | `namespace/Kind/name` | `prod/Deployment/web` |
| Cluster-scoped | `Kind/name` | `ClusterRole/view` |
| Custom kind (API group outside Kubernetes) | `namespace/Kind.group/name` | `prod/Certificate.cert-manager.io/web-tls` |

JSON uses these IDs as they are. DOT, Mermaid, PNG and SVG label a resource with its kind and name, abbreviating HorizontalPodAutoscaler, PodDisruptionBudget and PersistentVolumeClaim to HPA, PDB and PVC. They box resources by namespace when there is more than one, and by the `app.kubernetes.io/instance` label when the drawing has at least two values of it.

Each JSON node has:

- `id`: the resource ID.
- `group`: the color category (`workloads`, `networking`, `config`, `rbac`, `autoscaling` or `other`).
- `apiGroup`: the Kubernetes API group, empty for the core group.
- `namespace`: empty for a cluster-scoped kind.
- `declared`: `false` when the resource is not in the input and is only known because another one refers to it.

Each JSON edge has `from` and `to` (node IDs) and `reason`.

## Known Limitations

- **No CRD support** — Custom Resource Definitions are parsed but their internal references are not analyzed.
- **Custom cluster-scoped kinds show a namespace** — A kind such as cert-manager's `ClusterIssuer` is drawn with a namespace, because manifests do not say that a kind is cluster-scoped.
- **No Kustomize support** — Only raw YAML files and live clusters are supported as input.

## Configuration
Without `--config`, Cartographer reads `.cartographer.yaml` from the working directory, or from `$HOME` if the working directory has none. `cluster.kubeconfig` and `cluster.context` are the exception: a kubeconfig can run a command, so they are read only from the config file directly in `$HOME`, or from a file given with `--config`. In any other file, one in a subdirectory of `$HOME` included, they are ignored. An unknown key or a malformed file is an error, as is a `--config` path that does not exist. This applies to the home file also when a working-directory file is in use: if it exists but cannot be read or parsed, that is an error. A reference config ships with the repo at `.cartographer.yaml`.

### Default Exclusions

Cartographer excludes `ReplicaSet` and `Pod` by default. These are auto-managed by controllers (Deployments create ReplicaSets, which create Pods) and add noise to the graph. To see everything, override with an empty list in your config:

```yaml
exclude:
  kinds: []
```

### Full Config Reference

```yaml
cluster:                    # Read only from $HOME/.cartographer.yaml or a --config file
  kubeconfig: ""            # Path to kubeconfig (default: $KUBECONFIG or ~/.kube/config)
  context: ""               # Kube context (default: current-context)

exclude:
  kinds:                    # Resource kinds to exclude from ALL input modes
    - ReplicaSet            # (default) auto-managed by Deployments
    - Pod                   # (default) auto-managed by ReplicaSets, Jobs, etc.
  names:                    # name, Kind/name or namespace/Kind/name, to exclude from ALL input modes
    - kube-root-ca.crt      # (example) auto-created system ConfigMap
    - ClusterRoleBinding/system:*  # (example) ClusterRoleBindings whose name starts with system:
```

The `exclude` stanzas apply to every input mode. Kind matching is case-insensitive (`configmap` matches `ConfigMap`); name and namespace matching is case-sensitive. A `kinds` entry is an exact kind name and takes no globs. A `names` entry is `name`, `Kind/name` or `namespace/Kind/name`, and each part may use globs (`*`, `?`, `[a-z]`), with `\` to escape a glob character, as in `team\[1\]`; single-quote an entry that starts with `*` or `[`, as YAML requires (in double quotes `\[` is invalid YAML, which is an error). A plain `name` matches objects of any kind in any namespace. The kind part is the bare kind, without the `.group` suffix that an ID may show: write `Certificate/web-tls`, not `Certificate.cert-manager.io/web-tls`. A three-part entry matches the namespace shown in the node ID (so `default/Deployment/web` matches a Deployment with no `metadata.namespace` unless `--namespace` names another one), and matches a cluster-scoped object, which has none, only if its namespace part is `*`. An entry with a bad pattern, an empty part or more than three parts is ignored with a warning. A kind listed in `kinds` is not drawn at all, and every edge to or from it is dropped; an object excluded by `names` is still drawn while another resource refers to it by name.

## Repo Maintenance

### Lint

```bash
make lint
```
This runs golangci-lint with your configuration, ensuring consistent code style.

### Unit Testing

```bash
make test
```
The tests run with the race detector, which needs cgo and a C compiler. A coverage report is printed at the end, and the command fails if total coverage is under 85%.

### Building
To build Cartographer as a CLI executable:
```bash
make build
```
The binary is placed in the build/ directory.

### Docker
Cartographer can be containerized for easy deployment or CI/CD usage.

#### Build the Image
```bash
make docker
```

#### Analyze a Local Manifest
Mount your manifest file and an output directory:
```bash
docker run --rm \
  -v /path/to/manifest.yaml:/input/manifest.yaml \
  -v $(pwd)/output:/output \
  cartographer:latest analyze --input /input/manifest.yaml --output-file /output/graph.dot
```

#### Analyze a Helm Chart
The image does not include Helm. Render the chart on the host and pipe it into the container; `-i` keeps stdin open:
```bash
helm template my-release postgresql --repo https://charts.bitnami.com/bitnami --version 16.4.8 \
  | docker run --rm -i \
    -v $(pwd)/output:/output \
    cartographer:latest analyze --input /dev/stdin --output-file /output/postgresql.dot
```

## Releasing

Cartographer uses [GoReleaser](https://goreleaser.com/) for automated releases. Pushing a version tag triggers the GitHub Actions release pipeline, which runs CI and, if it passes, builds cross-platform binaries, creates a GitHub Release and updates the Homebrew cask. The binaries are not signed or notarized, so the cask removes the macOS quarantine attribute after installing.

```bash
git tag v1.0.0
git push origin v1.0.0
```

This will:
1. Build binaries for Linux, macOS, and Windows (amd64 + arm64)
2. Inject version, commit, and build date via `-ldflags`
3. Create a GitHub Release with archives and checksums

Run `cartographer version` to verify the build info.

## Contributing
Contributions are welcome! If you find a bug or have an improvement, feel free to:

1. Open an issue describing your idea or problem.
2. Submit a pull request with your changes and relevant tests.

## License
This project is licensed under the Apache 2.0 License. See the LICENSE file for full details.