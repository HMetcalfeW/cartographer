<img src="assets/CartographerMain.png" alt="cart-gopher logo" width="180">

# Cartographer

[![CI](https://github.com/HMetcalfeW/cartographer/actions/workflows/ci.yml/badge.svg)](https://github.com/HMetcalfeW/cartographer/actions/workflows/ci.yml)
[![Latest release](https://img.shields.io/github/v/release/HMetcalfeW/cartographer)](https://github.com/HMetcalfeW/cartographer/releases/latest)
[![License](https://img.shields.io/github/license/HMetcalfeW/cartographer)](LICENSE)

Cartographer reads Kubernetes manifests and shows which objects refer to which, and what is missing: objects, keys and ports.

This picture is made by `cartographer analyze examples/shop.yaml -o mermaid`. The ConfigMap with the dashed border is missing: a CronJob mounts it, and no file declares it.

```mermaid
flowchart LR
    n1["ConfigMap<br/>api-config"]
    n2["ConfigMap<br/>backup-script"]
    n3["CronJob<br/>backup"]
    n4["Deployment<br/>api"]
    n5["Ingress<br/>shop"]
    n6["Secret<br/>db-creds"]
    n7["Service<br/>api"]
    n3 --> n2
    n3 --> n6
    n4 --> n1
    n4 --> n6
    n5 --> n7
    n7 -.-> n4

    classDef workloads fill:#DAEEF3,stroke:#333
    classDef networking fill:#E2EFDA,stroke:#333
    classDef config fill:#FFF2CC,stroke:#333
    classDef missing fill:none,stroke:#333,stroke-dasharray:5 5
    class n3,n4 workloads
    class n5,n7 networking
    class n1,n6 config
    class n2 missing
```

## Install

```bash
brew install --cask HMetcalfeW/tap/cartographer
```

```bash
go install github.com/HMetcalfeW/cartographer@latest
```

You can also download a binary from the [releases page](https://github.com/HMetcalfeW/cartographer/releases). PNG and SVG output need [Graphviz](https://graphviz.org/download/) (`brew install graphviz`).

**kubectl plugin.** A binary named `kubectl-cartographer` on your `PATH` runs as `kubectl cartographer`. This adds that name next to an installed binary:

```bash
bin=$(command -v cartographer)
ln -s "$bin" "$(dirname "$bin")/kubectl-cartographer"
```

Run this way, the help leaves out `completion`, whose scripts complete `cartographer`. The repository has the krew manifest, [`.krew.yaml`](.krew.yaml), but the plugin is not in the krew index yet.

**Container image.** `ghcr.io/hmetcalfew/cartographer` has Graphviz, and no Helm or shell, so CI jobs that run inside an image (`container:` in GitHub Actions, `image:` in GitLab) cannot use it; use `docker run`. Its working directory is `/work`, it does not run as root, and it works with `--read-only --cap-drop ALL --network none --security-opt no-new-privileges`. Use `-i` to pipe manifests in, and mount a folder to read or write files. These commands use an example from a clone of this repository:

```bash
docker run --rm -i ghcr.io/hmetcalfew/cartographer analyze - -o png --out - < examples/shop.yaml > shop.png
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" ghcr.io/hmetcalfew/cartographer analyze examples/shop.yaml --out shop.svg
```

On Linux, `--user` is needed to write into a mounted folder, or to read a kubeconfig that only you can read.

**Signatures.** Releases after v0.7.0 sign the container image and `checksums.txt` with [cosign](https://github.com/sigstore/cosign), as the release workflow of this repository. Older releases are not signed. To check them with cosign 3, download `checksums.txt`, `checksums.txt.sigstore.json` and your archive from the releases page into one folder, and run this in it:

```bash
id='^https://github\.com/HMetcalfeW/cartographer/\.github/workflows/release\.yml@refs/(tags/v[^/]+|heads/main)$'
issuer=https://token.actions.githubusercontent.com

cosign verify --certificate-identity-regexp "$id" --certificate-oidc-issuer "$issuer" \
  ghcr.io/hmetcalfew/cartographer:latest

cosign verify-blob --certificate-identity-regexp "$id" --certificate-oidc-issuer "$issuer" \
  --bundle checksums.txt.sigstore.json checksums.txt &&
  shasum -a 256 --ignore-missing -c checksums.txt
```

On a Linux system without `shasum`, use `sha256sum --ignore-missing -c checksums.txt` as the last command.

## Quick start

### Draw a Helm chart

```bash
helm template ./chart | cartographer analyze -
helm template ./chart | cartographer analyze - --out chart.svg
```

The first command prints a tree. The second writes a picture. If the chart has dependencies that are not downloaded, run `helm dependency build ./chart` first.

### Check for broken references in CI

```bash
set -o pipefail
helm template ./chart | cartographer check -
```

The exit code is 0 when nothing is found, 1 when something is, and 2 on an error. `set -o pipefail` makes the step fail when `helm` fails.

Where you cannot use a pipe, write the chart to a file first, then run `cartographer check rendered.yaml`.

For manifests in the repository, `-o github` marks each finding in a pull request, on the line where its object starts. GitHub needs the path in the repository, so run `check` from the root, as this workflow step does after a checkout:

```yaml
      - name: Check the manifests
        run: docker run --rm -v "$PWD:/work" ghcr.io/hmetcalfew/cartographer check k8s -o github
```

GitHub marks at most 10 errors and 10 warnings of a step. The log has every finding, with its file and line. Output of `helm template` or `kustomize build` is not a file in the repository, so its findings are not marked on a line.

### Show what a pull request changes

This GitHub workflow compares the manifests in `k8s/` before and after a pull request, and keeps one comment up to date. The base branch must already have a `k8s/` folder.

```yaml
name: dependency diff
on: pull_request

permissions:
  contents: read
  pull-requests: write

jobs:
  diff:
    # A pull request from a fork has a read-only token, so it gets no comment.
    if: github.event.pull_request.head.repo.full_name == github.repository
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          fetch-depth: 2
          persist-credentials: false
      - name: Compare the manifests
        run: |
          # HEAD merges the pull request into its base branch, and HEAD^1 is that branch.
          git worktree add old HEAD^1
          docker run --rm -v "$PWD:/work" ghcr.io/hmetcalfew/cartographer \
            diff old/k8s k8s -o markdown > comment.md || [ $? -eq 1 ]
      - uses: marocchino/sticky-pull-request-comment@c3e6139e1aa911ef0265c0fbefdcf036f68acdfe # v4.0.2
        with:
          header: cartographer
          path: comment.md
```

For a Helm chart, add a step that renders the old and the new chart to two files, and compare the files.

### Flux Kustomizations and HelmReleases

`analyze` draws the `dependsOn` of Flux `Kustomization` and `HelmRelease` objects, with no other file. Give it the folder that holds your Flux manifests, or try it on these, which leave out the sources:

```bash
cartographer analyze - <<'EOF'
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata: {name: infra, namespace: flux-system}
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata: {name: apps, namespace: flux-system}
spec:
  dependsOn: [{name: infra}]
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: {name: redis, namespace: shop}
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: {name: api, namespace: shop}
spec:
  dependsOn: [{name: redis}]
EOF
```

```text
stdin (2 namespaces) · 4 resources · 2 links

flux-system/Kustomization.kustomize.toolkit.fluxcd.io/apps
└─ flux-system/Kustomization.kustomize.toolkit.fluxcd.io/infra  dependsOn
shop/HelmRelease.helm.toolkit.fluxcd.io/api
└─ shop/HelmRelease.helm.toolkit.fluxcd.io/redis                dependsOn
```

The objects that a `HelmRelease` installs are not in your manifests, so `check` reports a reference to one of them. Say what the release makes in one of these ways:

- Render the chart with the release name, namespace and values of the `HelmRelease`, and check it with your manifests. A chart often writes no namespace, so give it to `check` too: `helm template redis ./chart -n shop -f values.yaml | cartographer check -n shop clusters/ -`. This also checks keys and ports.
- Annotate the object that has the reference: `cartographer/ignore-missing: "Secret/redis: made by the HelmRelease redis"`.
- Name the object on the command line: `--assume-exists shop/Secret/redis`.

## Commands

The examples use the files in [`examples/`](examples). Run them from a clone.

### analyze: see the references

```bash
cartographer analyze examples/shop.yaml
```

```text
shop.yaml (namespace shop) · 6 resources · 6 links

CronJob/backup
├─ ConfigMap/backup-script (not in input)  volume
└─ Secret/db-creds                         env
Ingress/shop
└─ Service/api                             ingressBackend
   └─ Deployment/api                       selector
      ├─ ConfigMap/api-config              envFrom
      └─ Secret/db-creds (*)               env

(*) shown above
```

Each object is listed under the object that refers to it. The last column gives the reason, or all of them when there are several. A `?` after the reason means that the manifest marks the reference as optional.

On large input, `--focus Deployment/api` shows that object, what it needs and what needs it, one link away. `--depth 2` follows two links. A pattern is `name`, `Kind/name` or `namespace/Kind/name`, and each part may use `*`.

### check: find missing objects, keys and ports

[`examples/shop-typos.yaml`](examples/shop-typos.yaml) is `shop.yaml` with a wrong key and a wrong port:

```bash
cartographer check examples/shop-typos.yaml --images
```

```text
ERROR shop/CronJob/backup -> shop/ConfigMap/backup-script (volume): not in input
  at examples/shop-typos.yaml:63
ERROR shop/Deployment/api -> shop/Secret/db-creds (env): key "passwrd" not in input
  at examples/shop-typos.yaml:35
ERROR shop/Ingress/shop -> shop/Service/api (ingressBackend): port 8080 not in input
  at examples/shop-typos.yaml:5
WARN shop/CronJob/backup -> postgres:latest: image has no fixed tag or digest
  at examples/shop-typos.yaml:63
3 broken references; 1 unpinned image
```

The exit code here is 1. `check` exits 0 when it finds nothing, 1 when it finds something, and 2 on an error. The text output is empty when there is no finding, no skipped reference and no baseline entry that no longer applies.

The `at` line gives the file and line where the first object of the finding starts. For a pipe, the file is `stdin`. The line also names the Helm template when the manifest does. What `--cluster` reads has no `at` line.

**Keys.** `check` reports a key when a pod reads it from a ConfigMap or Secret that is in the input and has no such key. It looks at keys read in `env`, in the `items` of a volume, or as a `subPath`, and ignores optional ones. It reads only the names of keys and never prints a value.

**Ports.** `check` reports a port in two cases:

- An Ingress, a Gateway API route (also in a `requestMirror` filter), a webhook, an APIService or a CRD conversion webhook names a port that its Service does not have.
- No pod that a Service selects has its named `targetPort`. The container port also needs the protocol of the Service port (TCP when none is written). An init container counts only when it is a sidecar (`restartPolicy: Always`).

`check` also reports three mistakes that the API server accepts:

- a probe or lifecycle hook that names a port its own container does not have;
- a ServiceMonitor or PodMonitor that names a port nothing it selects has;
- a route with a `sectionName` that is no listener of its Gateway or ListenerSet, when that object is in the input.

`check` does not report:

- a probe or lifecycle hook in a container that no file gives an `image`, as in a patch without its base. If a patch does set an `image`, read it together with its base;
- a probe or lifecycle hook in a container of a custom kind that declares no ports, because the operator may add them;
- a named `targetPort` or a PodMonitor port, when one of the selected objects is of a custom kind and declares no ports, for the same reason;
- a named `targetPort` or a PodMonitor port on a Pod, Job or CronJob that declares no ports, because the test Pod of a chart has the labels of the app;
- the named `targetPort` of a headless Service (`clusterIP: None`), which Kubernetes ignores;
- the `targetPort` of an `ExternalName` Service, or a port that an Ingress, route, webhook, APIService or CRD conversion webhook names on it. A ServiceMonitor port on such a Service is still checked;
- a `sectionName` on a Gateway or ListenerSet that no file gives a listener, as in a patch without its base.

**Namespaces.** `check` looks for keys, ports and listeners only in the namespace that the reference writes. If it writes none, `check` uses the namespace of the referring object. If your manifests write the namespace on only some objects, pass it with `-n`.

**Placeholders.** A name that contains `${` is filled in later, for example by Flux, Kustomize or envsubst. `$NAME` and `$(NAME)` are names like any other. When `check` reads files:

- A reference that asks for a `${...}` name (an object, a key, a port or a listener) is a `placeholder` skip.
- A missing key, port or listener is not reported when a declared `${...}` name may be the one. For example, `${PREFIX}-key` may be `my-key`.
- A declared object name does not stand for another one. `shop-web` is reported as missing even when `${PREFIX}-web` is declared.
- A `${...}` in a port number field, such as `port: ${PORT}`, is a number. The port names of a Service that has one are still checked. A port that is asked for by number on that Service, and that it does not list, is a `placeholder` skip.
- A `${...}` in the `type` or `clusterIP` of a Service may make it `ExternalName` or headless (`None`). A port finding that this would remove is a `placeholder` skip. So is an empty selector of a Service that may become `ExternalName`, whose selector Kubernetes ignores.

`diff` reads a `${...}` name that is asked for as it is written. It reports the reference as broken only when the old input writes that exact name somewhere, or makes it, as a StatefulSet makes the names of its claims. It never lists such a reference as fixed. A declared `${...}` key, port or listener name still counts as one that may match, as in `check`. So when the change renames the key `my-key` to `${PREFIX}-key` while a Pod reads `my-key`, `diff` lists no broken reference. A `targetPort` or probe port that is a `${...}` is a number when the old or the new input also writes that `${...}` in a port number field, so `diff` does not list it as broken. With `--cluster`, every name is read as it is written.

**Placeholders in selectors.** A `${...}` in a selector value is compared with labels as it is written. So a Service with `app: ${APP}` in its selector is linked to the pods labelled `app: ${APP}`. Without `namespaceSelector.matchNames`, a selector looks in the namespace of its own object as written, so a Service in `shop` does not select pods in `${NS}`, while a monitor that names `shop` in `matchNames` may. A selector with a value that is not valid for another reason, such as a space, is ignored with a warning. `check --selectors` counts a selector as a `placeholder` skip when it selects nothing only until a `${...}` in it, or in a pod label, is filled in. A named `targetPort` or a monitor port is a `placeholder` skip too when a `${...}` in a selector or a label may change what is selected, so that the port may not be missing. `diff` lists such a port as broken when the old input did not lack it, and never lists it as fixed. With `--cluster`, a selector value is read as it is written, so a selector with `${` in a value is not valid and is ignored with a warning.

**Images.** `--images` also reports images that have no digest and either no tag or the tag `latest`. It reads containers and init containers of Pods, Deployments, DaemonSets, StatefulSets, ReplicaSets, Jobs and CronJobs. It also reads other objects with a pod template, such as an Argo Rollout (see [Supported kinds](#supported-kinds)).

An image without a tag whose last part has `${`, such as `registry/${IMAGE}`, is a `placeholder` skip, because the text may bring a tag. `${IMAGE}:latest` is reported.

**Repeated findings.** By default, Pods and ReplicaSets that belong to another object are left out. `check` also leaves out a finding that only repeats one about the controller of an object. For example, each of these is reported once, for the controller:

- a ConfigMap that a DeploymentConfig and its ReplicationController both lack;
- an image that a CronJob gave to its Jobs.

When `--exclude` leaves out the controller, the findings about the objects that it made are reported. For example, with `--exclude CronJob`, a missing ConfigMap and an image are reported for the Job.

**Selectors.** `--selectors` also reports a Service, PodDisruptionBudget or NetworkPolicy whose selector matches no pods in the input. It is off by default because operators often start the pods later.

- A selector with a label that Kubernetes sets on running pods, such as `statefulset.kubernetes.io/pod-name`, is not checked.
- A selector with a label that an application sets on its own pods, such as `vault-active`, is reported. Leave the object out with `--exclude`, or accept the finding with a baseline (below).

**Skips.** `check` skips a finding, and counts it in the summary, when:

| Skip name | When |
|---|---|
| `excluded` | the object or the referring object is excluded |
| `optional` | the reference is optional, or it is the `claimRef` of a PersistentVolume |
| `placeholder` | the name, port number or image is filled in later, or a `${...}` may change what a selector selects (see Placeholders above). Never with `--cluster` |
| `unread` | `--cluster` did not read that kind, or it read the kind in only some of its API groups and the reference names no group. For a ServiceMonitor or PodMonitor: it looks in a namespace that the run did not read. For a named `targetPort`, a selector or a PodMonitor: a kind that has pods could not be listed |
| `external` | the object is cluster-scoped and the input has no object of that kind, or the input has nothing in the object's namespace. A typo in a namespace is skipped too. Never with `--cluster -A`, which lists each kind that it reads in full |
| `created` | cert-manager, External Secrets or Sealed Secrets makes the Secret for an object in the input, or a StatefulSet makes the claim (see [Supported kinds](#supported-kinds)). The tree prints `(created)`. The keys of such a Secret are not checked, even when a file declares it too. Never with `--cluster` |
| `assumed` | `--assume-exists` names the object, or a cluster or Flux normally has it. Examples: the `default` ServiceAccount, the Service `default/kubernetes`, the `cluster-admin` ClusterRole, the ServiceAccount `kube-system/horizontal-pod-autoscaler` and the GitRepository `flux-system/flux-system` |
| `annotated` | the referring object has the annotation below. It also covers a missing key, port or listener of the object that the annotation names |
| `baselined` | the `--baseline` report lists it |

- A StorageClass is also `optional` for a PersistentVolume, for a claim with a `volumeName`, and when a PersistentVolume in the input has that `storageClassName`. Such a volume needs no class.
- The input has something in a namespace when an object of the input is in it. An object of a custom kind does not count when it writes no namespace and no CustomResourceDefinition in the input gives its scope. With `-n`, it counts. The namespace of the referring object is never `external`.
- For a selector, `external` means that the input has no pods or pod templates in the namespace of the object that has the selector.
- For a key, `assumed` means that the ConfigMap or Secret has no keys at all, so something fills it later. It also covers `token`, `ca.crt` and `namespace` in a service account token Secret, because the cluster fills them in.

**Annotation.** Put `cartographer/ignore-missing` on the object that has the reference. For a Deployment, put it on the Deployment, not on its pod template.

```yaml
metadata:
  annotations:
    cartographer/ignore-missing: "Secret/db-password: added by the deploy job"
```

- Each entry is `PATTERN: reason`. The reason is required.
- The pattern names the object after `->`, or for a probe or lifecycle hook the object itself.
- Separate entries with `;` or a new line.
- The annotation does not cover what `--images` or `--selectors` report.

**Objects made by something else.** An operator or a script may create an object that no manifest declares. Name it with `--assume-exists` and a pattern. This does not cover keys, ports or listeners.

```bash
cartographer check examples/shop.yaml --assume-exists 'shop/ConfigMap/backup-*'
```

```text
0 broken references; 1 skipped (1 assumed)
```

**Baseline.** To accept what is missing today and fail only on new findings, save a report once and pass it later:

```bash
cartographer check examples/shop.yaml -o json --out baseline.json
cartographer check examples/shop.yaml --baseline baseline.json
```

```text
0 broken references; 1 skipped (1 baselined)
```

The first command exits 1 because it has a finding. The second exits 0. The summary also says how many baseline entries no longer apply.

To add what is new since then, write the report over the baseline:

```bash
cartographer check examples/shop.yaml --baseline baseline.json --out baseline.json
```

Writing over the baseline only adds entries. If it would drop one, `check` refuses to write. To drop the entries that no longer apply, write the report again without `--baseline`.

### why: what depends on an object

```bash
cartographer why Secret/db-creds --file examples/shop.yaml
```

```text
Secret/db-creds
├─ CronJob/backup      env
└─ Deployment/api      env
   └─ Service/api      selector
      └─ Ingress/shop  ingressBackend
```

Without `--file`, `why` reads stdin. `cartographer why Secret/db-creds Ingress/shop --file examples/shop.yaml` prints the shortest chain from the second object to the first. The exit code is 1 when there is no such chain.

### diff: compare two inputs

```bash
cartographer diff examples/shop.yaml examples/shop-next.yaml
```

```text
~ resource shop/Deployment/api
    needed by shop/Service/api (selector)
+ link shop/Deployment/api -> shop/ConfigMap/api-settings (envFrom)
- link shop/Deployment/api -> shop/ConfigMap/api-config (envFrom)
! broken reference shop/Deployment/api -> shop/ConfigMap/api-settings (envFrom): not in input
    at examples/shop-next.yaml:33
1 resource and 2 links changed; 1 reference broken
```

`diff` reads two inputs, the old one first. Each is a file or a folder, and one of them may be `-` for stdin.

It prints the objects and references that were added or removed, and calls them `resource` and `link`. A `link` there is one reason, so two reasons between the same two objects are two links. It also prints the objects whose content changed, and what needs them. An object has changed when its annotations differ, or when anything outside `metadata` and `status` differs. A new label alone does not count. `diff` does not show which field changed.

A ConfigMap or Secret that Kustomize renamed by its hash, because its content changed, is one change: `~ resource NEW-ID (was OLD-NAME)`. It stays two changes when the new input still refers to the old name, or when it is not clear which name replaced which.

**Broken and fixed references.** `diff` always lists the references that the change breaks and fixes. It uses the rules of `check` without `--images`, `--selectors` or a baseline. The annotation counts, and a CustomResourceDefinition in either input counts for both.

- `! broken reference`: `check` reports it for the new input. For the old input, `check` neither reports it nor skips it as `external`. `diff` also lists a reference to an object that the change removes, or that nothing makes any longer, when the new input then has nothing in that namespace, or no object of that cluster-scoped kind. `check` alone skips such a reference as `external`.
- `* fixed reference`: `check` reports it for the old input. For the new input, `check` neither reports nor skips it.

`diff` also does not list a reference in these cases:

- A missing key is not fixed when the whole Secret is gone.
- When the old input lacks a whole object, and the new input has it without the key, port or listener that is needed, the reference is neither broken nor fixed.
- A finding that `check` leaves out as a repeat counts as reported. So when the change removes a CronJob and keeps its Job, the reference of the Job is not broken. In the same way, a finding that is left out of the new input as a repeat is not fixed.
- A port is not fixed when the Service or monitor stays and no longer selects the object that lacked it.

A missing key, port or listener can still be listed as fixed when `check` can no longer tell, as when the new input declares a `${...}` name that may be the one.

`-o markdown` writes a pull request comment. The broken references come first, in a table of at most 20 rows. The fixed ones are only counted.

Compare rendered manifests on both sides, because objects read from a cluster have fields that the server added. To compare a release with a chart, use `helm get manifest` on one side. On the other, use `helm template --no-hooks` with the values of the release. A Secret that a chart generates on every render shows as changed every time. Leave it out with `--exclude`.

The exit code is 0 when there is nothing to list, 1 when there is, and 2 on an error.

### version and completion

`cartographer version` prints the version, commit and build date. A binary from `go install` prints its version, and `unknown` for the commit and date. A `go build` in a clone prints the commit and the date of that commit, not of the build.

`cartographer completion` writes a completion script for bash, zsh, fish or PowerShell. To load it in the current bash session:

```bash
source <(cartographer completion bash)
```

This needs the `bash-completion` package, and it does not work in the bash 3.2 that comes with macOS. `cartographer completion bash --help` (or `zsh`, `fish`, `powershell`) says how to load it in every session.

## Reference

### Flags

| Flag | Commands | What it does |
|---|---|---|
| `-o`, `--output` | analyze, check, diff | Output format |
| `--out` | analyze, check, diff | Write to a file |
| `-f`, `--file` | why | File or folder to read, or `-` for stdin; repeatable |
| `--exclude` | all four | Leave out kinds or objects |
| `--refs` | all four | Add references from a file |
| `-n`, `--namespace` | all four | Namespace of objects that name none; with `--cluster`, the namespace to read |
| `--cluster` | analyze, check, why | Read a live cluster |
| `-A`, `--all-namespaces` | analyze, check, why | With `--cluster`, read all namespaces |
| `--context` | analyze, check, why | With `--cluster`, the kubeconfig context |
| `--focus` | analyze | Show only what surrounds the matching objects |
| `--depth` | analyze | How many links `--focus` follows (default 1) |
| `--assume-exists` | check | Treat matching objects as present; repeatable |
| `--baseline` | check | Do not report what an earlier report lists |
| `--images` | check | Also report unpinned images |
| `--selectors` | check | Also report selectors that match no pods |
| `--config` | every command | Config file |
| `-q`, `--quiet` | every command | Print errors only |
| `-v`, `--verbose` | every command | Print debug messages |
| `-h`, `--help` | every command | Print help |
| `--no-descriptions` | completion | Leave descriptions out of the completion script |

`--out` never writes over what the run reads: a config file, a `--refs` file, with `--cluster` a kubeconfig and the certificate, key and token files that its context in use names, stdin that is redirected from a file, a file named as a PATH, even one without an object, or a kustomization file. In a folder, a file without an object is read too: only an earlier JSON report of the same command, or an empty file, is written over. The `--baseline` report is not covered, so it can be refreshed in place, with `-o json` or a `.json` name, unless that would drop one of its entries. A file that is there already is written in place, so it keeps its mode, owner, ACLs and other names. A write that fails puts back what the file held, if the file can be read. A run that is killed or loses power while writing can leave it incomplete.

On macOS and Linux, an `--out` that names a descriptor which the command was given (`/dev/stdin`, `/dev/stdout`, `/dev/stderr`, `/dev/fd/N`, `/proc/self/fd/N` or a link to one of these) works like the shell's `>&N`: the report is written through that descriptor, at its position or, after `>>`, at the end, and nothing is truncated. A descriptor that was not given, or that is open only for reading, is an error. On every system, the name of the file that stdout or stderr goes to is written through that stream in the same way. A failed write there puts nothing back. As such a write would not replace a `--baseline` report, `--out` is refused when it is the baseline and would be written this way.

### Input

- **Files, folders or stdin.** `analyze` and `check` take one or more paths, one of which may be `-` for stdin. Without a path they read stdin. Several paths are read as one input, so an object in one may be referred to from another: `cartographer check base/ rendered.yaml`, or `k8s/*.yaml`. A folder is read with its subfolders (`.yaml`, `.yml`, `.json`). Names that start with a dot and linked folders are skipped. A `.yaml`, `.yml` or `.json` entry that is a special file rather than a regular file, such as a pipe or a link to a device, is skipped with a warning. A file that does not parse is an error. A document without a `kind` is an error too, but in a folder, or in one of several files, it is skipped with a warning (such as a Helm values file).
- **Lost objects.** Input that would drop or change an object without notice is an error, also in a folder: a second object with no `---` before it, also one after a `...` line; a repeated `kind`, `metadata` or `items`, a second value for `metadata.name`, `metadata.generateName` or `metadata.namespace`, or a `<<` that replaces one of these; a list with objects outside `items`; a `List` with no `items` but with other fields, such as a misspelled `items`; `kind`, `apiVersion` or `metadata` inside `metadata`; and a mapping among labels, annotations or the data of a ConfigMap or Secret. A `%YAML` directive for a version other than 1.1 is an error too.
- **Helm and Kustomize** are not run by Cartographer. Pipe their output in: `helm template ./chart | cartographer analyze -` or `kustomize build overlays/prod | cartographer check -`. A Helm chart folder is an error. In a Kustomize folder, the files are read as they are written.
- **A live cluster.** `cartographer analyze --cluster -n prod` reads with your kubeconfig. Without `-n`, it uses the namespace of the context. Cluster-scoped objects are listed only with `-A`, except the ClusterRoleBindings that grant to ServiceAccounts of the namespace. A kind that you may not list is skipped with a warning. For ClusterRoleBindings without `-A`, only `-v` shows it, unless the refusal comes after the first page, which prints the warning. A kind that the server does not serve is left out. Any other failed read, such as a server error or a timeout, stops the run with exit code 2, and nothing is written. To run without that kind, name it in `--exclude` or in the config's `exclude.kinds`; the failure is then a warning. `--exclude` replaces the config's `exclude` keys and the default that leaves out owned Pods and ReplicaSets, so they come back. With `--refs`, the kinds that the file names are read too (see [Custom resources](#custom-resources)).

A reference without a namespace means the object in the same namespace. If there is none, it can mean the only object of that kind and name, when it or the referring object has no `metadata.namespace`. An object without a namespace is in `default`.

With `-n` on files or stdin, an object without a namespace is in the one that `-n` names, and nothing is guessed across namespaces. The one exception is a reference without a namespace from a cluster-scoped object.

### Output formats

`analyze -o` takes these. Without `-o`, the extension of `--out` picks the format, and without `--out` it is the tree.

| Format | Extensions | Notes |
|---|---|---|
| `tree` | `.txt` | Default |
| `dot` | `.dot`, `.gv` | For Graphviz |
| `mermaid` | `.mmd`, `.mermaid` | GitHub shows it in Markdown |
| `json` | `.json` | For other programs |
| `png` | `.png` | Needs Graphviz and `--out` (`--out -` for stdout) |
| `svg` | `.svg` | Needs Graphviz and `--out` (`--out -` for stdout) |

`check` writes `text`, `json` or `github`. `diff` writes `text`, `json` or `markdown`. Without `-o`, the extension of `--out` picks the format of `check` and `diff`: `.json` is `json`, `.txt` is `text`, and for `diff` both `.md` and `.markdown` are `markdown`. Stdout and every other extension get `text`, and an explicit `-o` wins over any extension. Text from a manifest that GitHub Actions could read as a command, such as `##[error]`, is written with an escape.

Pictures and JSON hold only objects that have a link. In a picture, a solid line is a reference, a dashed line is a selector, and a dotted line is an owner (a thick arrow in Mermaid). An object that is not in the input has a dashed border. Objects are boxed by namespace and by the `app.kubernetes.io/instance` label when there is more than one.

```bash
cartographer analyze examples/sample-manifests.yaml --out example.png
```

![References between the objects of a small web application](assets/example.png)

### IDs and JSON

| Object | ID | Example |
|---|---|---|
| Namespaced | `namespace/Kind/name` | `shop/Deployment/api` |
| Cluster-scoped | `Kind/name` | `ClusterRole/view` |
| Custom kind | `namespace/Kind.group/name` or `Kind.group/name` | `shop/Certificate.cert-manager.io/web` |

The JSON of `analyze` has `schemaVersion` (1), `nodes` and `edges`:

| Field | Meaning |
|---|---|
| `nodes[].id` | ID, as above |
| `nodes[].kind`, `apiGroup`, `namespace`, `name` | The parts of the object. `apiGroup` is empty for the core group, `namespace` for cluster-scoped objects |
| `nodes[].category` | `workloads`, `networking`, `config`, `rbac`, `autoscaling` or `other` |
| `nodes[].declared` | `false` when the object is not in the input |
| `edges[].from`, `to` | IDs. `from` refers to, selects or owns `to` |
| `edges[].reason` | See the table of kinds below |
| `edges[].optional` | `true` when the manifest marks the reference optional |

The JSON of `check` has `schemaVersion`, `findings` (`from`, `to`, `reason`) and `skipped` (the same, and `why`: a skip name, such as `placeholder`). A finding about a key, a port or a listener has `key`, `port` or `section`; then `to` is in the input and lacks it. A port finding also has `protocol`, such as `UDP`, when a selected pod has the port name, but not under that protocol. For a probe or lifecycle hook, `from` and `to` are the same object, and `reason` is the field, such as `livenessProbe` or `preStop`. For an image, `to` is the image and `reason` is `unpinnedImage`. For a selector, `to` is the selector and `reason` is `emptySelector`. `file`, `line` and `template` say where `from` is declared, when that is known. A baseline ignores them.

The JSON of `diff` has `schemaVersion`, `resources.added`, `resources.removed`, `resources.changed` (`id`, and `neededBy` with `from`, `reason` and `changed`), `links.added` and `links.removed`. Each link has `from`, `to` and `reason`. `neededBy[].changed` is `true` when its `from` itself changed or is new. A renamed ConfigMap or Secret has `was`, its old ID. `broken` and `fixed` hold findings as `check` writes them; `fixed` ones have no `file` or `line`.

### Exclusions and config file

By default, Pods and ReplicaSets that belong to another object are left out. `--exclude` takes kinds (`Secret`, `Certificate.cert-manager.io`) or `[namespace/]Kind/name` patterns, separated by commas. It replaces that default and the config file's `exclude` keys. `--exclude ''` leaves out nothing.

Cartographer reads `.cartographer.yaml` from the working directory, or else from `$HOME`. `--config` names another file.

```yaml
cluster:          # read only from $HOME/.cartographer.yaml or a --config file
  kubeconfig: ""  # default: $KUBECONFIG, else ~/.kube/config
  context: ""     # default: the current context
exclude:
  kinds: [Event]  # replaces the default; [] leaves out no kind
  names:          # name, Kind/name or namespace/Kind/name
    - kube-root-ca.crt
    - "ClusterRoleBinding/system:*"
```

- An unknown key or a file that cannot be parsed is an error. When the file in the working directory is used, this also applies to the one in `$HOME`.
- Keys are exact: `Exclude` is not `exclude`.
- A `.cartographer.yaml` in the working directory or `$HOME` must be a regular file or a link to one, so a link to `/dev/null` is an error. `--config /dev/null` reads no settings.
- `cluster` settings in any other file are ignored with a warning, because a kubeconfig can run a command.
- Each part of a pattern may use `*`, `?` and `[a-z]`. `\` escapes one of these. Quote a YAML entry that starts with `*` or `[`. Put a pattern that has a `\` in single quotes: in double quotes, `"mig-\*"` is a YAML error.
- An object with `generateName: mig-` is called `mig-*`, and the next ones `mig-*(2)` and so on. The pattern `mig-*` matches all of them, and `mig-\*` only the first.
- Kinds ignore case. Names and namespaces do not. A three-part pattern matches a cluster-scoped object only if its namespace part is `*`.
- An excluded object is not drawn, also when another object refers to it.

### Custom resources

These references in custom resources need no file:

- the main references of cert-manager, External Secrets, Flux and prometheus-operator objects;
- the pod template of a custom resource, such as an Argo Rollout (see [Supported kinds](#supported-kinds)).

Cartographer does not know the other references inside custom resources. `--refs` reads them from a file with a `nameReference` list, the format of Kustomize's configuration. You can repeat `--refs`.

[`examples/refs/keda.yaml`](examples/refs/keda.yaml) says where KEDA's ScaledObject names its workload and its TriggerAuthentication:

```bash
cartographer analyze - --refs examples/refs/keda.yaml <<'EOF'
apiVersion: keda.sh/v1alpha1
kind: ScaledObject
metadata: {name: api, namespace: shop}
spec:
  scaleTargetRef: {name: api}
  triggers:
    - {type: kafka, authenticationRef: {name: kafka}}
---
apiVersion: keda.sh/v1alpha1
kind: TriggerAuthentication
metadata: {name: kafka, namespace: shop}
EOF
```

```text
stdin (namespace shop) · 2 resources · 2 links

ScaledObject.keda.sh/api
├─ Deployment/api (not in input)        scaleTargetRef
└─ TriggerAuthentication.keda.sh/kafka  authenticationRef
```

The reason in the output is the last part of the field path. When the last part is `name`, it is the part before it.

**Rules.**

- A file can correct a built-in reference of cert-manager, External Secrets, Flux and prometheus-operator objects. The rules of the file are tried first. So a rule for the same path and another target kind decides what a reference without a `kind` means.
- A rule adds nothing when a built-in reference of the same object already names the same target. There is one exception. When the built-in reference is optional and the field of the rule is not, the rule adds its reason, so `check` reports a missing target.
- A missing object of a custom cluster-scoped kind, such as KEDA's `ClusterTriggerAuthentication`, is shown with a namespace. It is shown without one when the `nameReference` entry gives the `group` and the scope is known.
- The scope is known from the CustomResourceDefinition in the input, or from the cluster that `--cluster` reads. For `ClusterIssuer` and `ClusterSecretStore` it is always known.
- A `--refs` file does not change what selectors match.
- The file that [Argo Rollouts publishes](https://raw.githubusercontent.com/argoproj/argo-rollouts/master/docs/features/kustomize/rollout-transform-kustomize-v5.yaml) works unchanged.

**With `--cluster`.**

- Each kind that a `--refs` file names, on either side of a reference, is looked up on the server and read like a built-in kind. A cluster-scoped kind is read only with `-A`.
- A kind that the server does not have is left out. A kind that you may not list is skipped with a warning. Any other failed read stops the run, as for a built-in kind.
- This lookup needs Kubernetes 1.27 or newer. On an older server the run stops with an error.
- A rule that names a built-in kind without a group does not read a custom kind of that name from a cluster. Write the group.
- A custom kind that no `--refs` file names is not read from a cluster, even one that needs no file. To read it, or a custom workload such as an OpenKruise CloneSet, one rule that is true of it is enough:

```yaml
nameReference:
  - {kind: ConfigMap, fieldSpecs: [{kind: CloneSet, group: apps.kruise.io, path: spec/template/spec/volumes/configMap/name}]}
```

### Supported kinds

<details>
<summary>Kinds and reason names</summary>

`†`: read from manifests only, not with `--cluster`.

| Object | What it refers to | Reasons |
|---|---|---|
| Pod, Deployment, DaemonSet, StatefulSet, ReplicaSet, Job, CronJob | Secrets (also those of older volume plugins, such as `cephfs` and `azureFile`), ConfigMaps (also projected), PVCs, CSI Secrets, ServiceAccount (also by the old field `serviceAccount`), pull Secrets, PriorityClass, RuntimeClass †, ResourceClaims, ResourceClaimTemplates, StorageClass and VolumeAttributesClass of ephemeral volumes | `volume`, `env`, `envFrom`, `serviceAccount`, `imagePullSecret`, `priorityClass`, `runtimeClass`, `resourceClaim`, `resourceClaimTemplate`, `storageClass`, `volumeAttributesClass` |
| Any other kind with containers at `spec.template.spec.containers`, such as an Argo Rollout, an OpenKruise CloneSet, a Knative Service or a ReplicationController † | The same as a Pod. Selectors match the labels at `spec.template.metadata.labels`. | The same as a Pod |
| StatefulSet | Also its Service, the StorageClasses and VolumeAttributesClasses of its claim templates, and the claims that it makes | `serviceName`, `storageClass`, `volumeAttributesClass`, `creates` |
| PersistentVolumeClaim | PersistentVolume, StorageClass, VolumeAttributesClass, source claim | `volumeName`, `storageClass`, `volumeAttributesClass`, `dataSource` |
| PersistentVolume | StorageClass, claim, CSI Secrets | `storageClass`, `claimRef`, `csiSecret` |
| ServiceAccount | Pull Secrets, Secrets | `imagePullSecret`, `secret` |
| Service | Pods that its selector matches | `selector` |
| NetworkPolicy | Pods that `spec.podSelector` matches | `podSelector` |
| PodDisruptionBudget | Pods that its selector matches | `pdbSelector` |
| Ingress | Backend Services and resources, TLS Secrets, IngressClass | `ingressBackend`, `tlsSecret`, `ingressClass`, `creates` |
| IngressClass | Parameters object | `parameters` |
| Gateway † | GatewayClass, certificate Secrets, parameters object | `gatewayClass`, `certificateRef`, `parametersRef`, `creates` |
| HTTPRoute, GRPCRoute, TLSRoute, TCPRoute, UDPRoute † | Parents (such as Gateways), backends (such as Services), also those of `requestMirror` filters | `parentRef`, `backendRef` |
| ListenerSet † | Gateway, certificate Secrets | `parentRef`, `certificateRef`, `creates` |
| GatewayClass † | Parameters object | `parametersRef` |
| ValidatingWebhookConfiguration, MutatingWebhookConfiguration † | Webhook Services | `webhookService` |
| APIService † | Its Service | `apiService` |
| CustomResourceDefinition † | Conversion webhook Service (`apiextensions.k8s.io/v1`) | `conversionWebhook` |
| ValidatingAdmissionPolicyBinding, MutatingAdmissionPolicyBinding † | The policy | `policy` |
| HorizontalPodAutoscaler | Scale target, described object of a metric | `scaleTargetRef`, `describedObject` |
| VerticalPodAutoscaler † | Target | `targetRef` |
| RoleBinding, ClusterRoleBinding | Role or ClusterRole, ServiceAccounts | `roleRef`, `subject` |
| Certificate, Issuer (cert-manager) † | Issuer or ClusterIssuer, CA Secret of an Issuer; a Certificate makes its `secretName` Secret | `issuerRef`, `secretName`, `creates` |
| ExternalSecret, PushSecret † | SecretStore or ClusterSecretStore; an ExternalSecret makes a Secret | `secretStoreRef`, `secretStoreRefs`, `creates` |
| SealedSecret (`bitnami.com`) † | The Secret that it makes | `creates` |
| Flux Kustomization, HelmRelease † | Source or chart, what it depends on, `substituteFrom` Secrets and ConfigMaps | `sourceRef`, `chartRef`, `dependsOn`, `substituteFrom` |
| Flux Alert † | Provider | `providerRef` |
| GitRepository, OCIRepository, HelmRepository, Bucket, Provider, Receiver (Flux) † | Secret | `secretRef` |
| Prometheus, Alertmanager † | ServiceAccount | `serviceAccountName` |
| ServiceMonitor † | Services whose own labels its selector matches, the Secrets its endpoints name for authorization and TLS | `selector`, `credentials`, `secret`, `keySecret` |
| PodMonitor † | Pods that its selector matches | `selector` |
| Any object | Objects that it owns | `ownerRef` |

- The references of the custom kinds were taken from `cert-manager.io/v1`, `external-secrets.io/v1` (PushSecret: `v1alpha1`), Flux `v1` (HelmRelease: `v2`) and `monitoring.coreos.com/v1`.
- The Secret of an ExternalSecret is `spec.target.name`, or else its own name. It makes none when `creationPolicy` is `Merge` or `None`, or when `target.manifest` is set.
- A SealedSecret makes the Secret of its own name, in its own namespace.
- A claim that something refers to and no file declares counts as made by a StatefulSet when its name is `<template>-<statefulset>-<number>`, also with a number beyond the replicas.
- An Ingress, Gateway or ListenerSet makes Secrets only with one of the annotations `cert-manager.io/issuer` and `cert-manager.io/cluster-issuer`, not both. An Ingress also does with `kubernetes.io/tls-acme: "true"` and neither of the two. As in cert-manager, `cluster-issuer` with `issuer-kind` or `issuer-group` makes none, and neither does an Ingress with one `secretName` in two `tls` entries. Otherwise these are the Secrets of each `tls` entry with a host, or of each HTTPS or TLS listener with a hostname. A listener counts only when its Secret is in the same namespace, its `mode` is not `Passthrough` and `cert-manager.io/ignore-tls-listeners` does not name it.
- A Service, PodDisruptionBudget or NetworkPolicy that selects by pod name, pod index or Job name (such as `statefulset.kubernetes.io/pod-name: kafka-0`) is linked to that StatefulSet or Job.

</details>

### Limits

- A name inside ConfigMap data, a command argument, an environment value or a DNS name is not a reference.
- Selectors match the pod labels of Pods, Deployments, DaemonSets, StatefulSets, ReplicaSets, Jobs and CronJobs, and of other objects with containers at `spec.template.spec.containers`. They do not match a custom kind that keeps its pods elsewhere, such as a Rollout that uses `workloadRef`.
- The `ingress` and `egress` rules of a NetworkPolicy are not read.
- `check` leaves a numeric `targetPort` alone: a container may listen on a port that it does not declare. It leaves a named one alone for a headless or ExternalName Service, when a selected custom workload declares no ports, and when only Pods, Jobs and CronJobs that declare none are selected.
- ingress-nginx also accepts the `targetPort` in an Ingress backend. `check` goes by the Kubernetes API, which means the `port`.
- A monitor that selects nothing is not reported: it often selects what a cluster or an operator provides. Its `targetPort` and `portNumber` are not checked. A PodMonitor port that only an injected sidecar has is reported; the annotation silences it.
- When several objects that a monitor selects lack a port, the finding names the first that is not excluded. Rewrite the baseline when the exclusions change.
- Of the custom kinds, only the references in [Supported kinds](#supported-kinds) are built in. A Flux `valuesFrom` or `decryption`, the `basicAuth` of a monitor, or a Secret that a SecretStore names, is not.
- `why` and `--focus` do not lead from an Ingress to the Certificate that makes its Secret, because the link runs from the maker to the Secret.
- `check` reports a reference to an object or key that a controller or a hook adds later, except to a Secret or claim with a `creates` link. A Secret that a database operator writes, for example, is reported.
- An object indented below the one before it, with no `---`, is found only when it lands in `metadata`, in its labels or annotations, or in the data of a ConfigMap or Secret. Under `spec`, `roleRef`, `rules`, `webhooks` or another field it is not found, and nothing inside a `<<` merge source is checked.
- Two rare inputs are refused though nothing is lost: a file with CR line ends only that ends in an empty document, and a `%TAG` directive on a `---` or `...` line.

### Upgrading from v0.6.0

<details>
<summary>What changed</summary>

**Commands and flags**

| v0.6.0 | Now |
|---|---|
| `--input FILE`, `-i FILE` | `analyze FILE` |
| `--input /dev/stdin` | `analyze -` |
| `--chart`, `-c`, `--release`, `-l`, `--values`, `--version` | `helm template ... \| cartographer analyze -`. `-v` now means `--verbose` |
| `--output-format F` | `-o F` |
| `--output-file FILE` | `--out FILE` |

**Behavior**

- The default output is a tree. It was DOT: use `-o dot`.
- An object's ID and JSON `id` include the namespace (`default/Deployment/web`, was `Deployment/web`). References stay inside a namespace.
- Selectors match pod template labels, not the labels of the controller.
- There are more links: those of the custom kinds and monitors in [Supported kinds](#supported-kinds), and to the Secrets that cert-manager or External Secrets make.
- Only Pods and ReplicaSets that belong to another object are left out. It was all of them.
- With `--cluster` and no `-n`, the namespace of the context is read. It was `default`.
- An error exits 2 (was 1). `check`, `diff` and `why` use 1 for their answer.
- Input that does not parse is an error. It could be skipped before.
- Progress messages are no longer printed.
- In DOT, Mermaid and pictures, links no longer show their reason, and Mermaid node IDs are `n1`, `n2` and so on. The tree and the JSON have the reasons.

**Reason names**

| v0.6.0 | Now |
|---|---|
| `secretRef` | `volume`, `env`, `envFrom` or `imagePullSecret` |
| `configMapRef` | `volume`, `env` or `envFrom` |
| `pvcRef` | `volume` |
| `serviceAccountName` | `serviceAccount` |

**JSON**

- New: `schemaVersion`.
- Objects without a link are left out. They were listed.
- Nodes: `group` is now `category`. New: `kind`, `apiGroup`, `namespace`, `name`, `declared`.
- Edges: new `optional`.

**Config file**

- A `log:` section, which the old sample had, is now an error. Delete it. `log.level` is gone.
- Any unknown key, or a file that cannot be parsed, is an error. It was a warning.
- Environment variables such as `CLUSTER` no longer set config keys.
- `.cartographer.json` and `~/.cartographer.yml` are not read.
- `cluster` settings are read only from the home file or a `--config` file.
- `exclude.names` takes patterns.
- An excluded object that others refer to is no longer drawn.

</details>

## Development

Go 1.27 or later. `make lint` runs golangci-lint. `make test` runs the tests with the race detector, which needs a C compiler, and fails under 85% coverage. `make build` puts binaries in `build/`. `make docker` builds the image. `make vuln` runs govulncheck, and `make scan-image` scans the Alpine packages of that image with OSV-Scanner.

A pushed version tag runs the release workflow: binaries, a GitHub release, the Homebrew cask and the container image. The tagged commit must have passed CI on `main`. The message of the tag, without its first line, opens the release notes. cosign signs the checksums and the image. The binaries have no Apple signature, so the cask removes the macOS quarantine attribute. A GitHub App with write access to `homebrew-tap` pushes the cask; the workflow reads its client ID from the variable `HOMEBREW_APP_CLIENT_ID` and its key from the secret `HOMEBREW_APP_PRIVATE_KEY`. If the workflow of the newest tag has to be fixed before anything is published, `gh workflow run release.yml -f tag=v1.2.3` publishes that tag with the workflow of `main`.

Issues and pull requests are welcome. Please include tests.

## License

Apache 2.0. See [LICENSE](LICENSE).
