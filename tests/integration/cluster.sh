#!/usr/bin/env bash
# Sets up and tears down the kind cluster of the integration test, for
# `make integration-cluster-up` and `make integration-cluster-down`.
# Usage: ./tests/integration/cluster.sh up|down
#
# No name or path here comes from a variable of make or of the environment,
# because one that did could point at the developer's own cluster or files.
# kind and kubectl read and write only a kubeconfig under the build folder.

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."
ROOT="$(pwd -P)"
DIR="$ROOT/build/integration-test"
BINARY="$DIR/cartographer"
CONFIG="$DIR/kubeconfig"
CLUSTER=cartographer-integration
NAMESPACE=cartographer-test
# Written when up creates the cluster: its certificate authority, so that down
# deletes that cluster and no other of its name.
RECORD="$DIR/created-$CLUSTER"

# A linked folder would have up write, and down remove, files somewhere else.
for folder in "$ROOT/build" "$DIR"; do
    if [ -L "$folder" ]; then
        echo "  '$folder' is a symlink, so nothing is written or removed. Remove the link first." >&2
        exit 1
    fi
done

# Every call names the context, because the current one can be another cluster.
# The developer's kubectl preferences and cache are left alone too.
kc() {
    KUBERC=off kubectl --kubeconfig "$CONFIG" --context "kind-$CLUSTER" --cache-dir "$DIR/cache" "$@"
}

# cluster_exists matches the whole name, and ends the script when the clusters
# cannot be listed.
cluster_exists() {
    local clusters
    clusters=$(kind get clusters) || exit 1
    grep -qxF -- "$CLUSTER" <<<"$clusters"
}

# A new file holds this cluster alone, and nothing is written through a link.
export_kubeconfig() {
    rm -f "$CONFIG"
    kind export kubeconfig --name "$CLUSTER" --kubeconfig "$CONFIG"
}

# authority prints the certificate authority of the cluster in CONFIG, which kind
# makes anew for each cluster. It fails unless there is exactly one.
authority() {
    awk '$1 == "certificate-authority-data:" && $2 != "" { print $2; n++ } END { exit n != 1 }' "$CONFIG"
}

up() {
    local ca
    mkdir -p "$DIR"
    go build -o "$BINARY" .
    echo "  Binary: $BINARY"

    if cluster_exists; then
        echo "  Cluster '$CLUSTER' already exists, reusing."
        export_kubeconfig
    else
        echo "  Creating kind cluster '$CLUSTER'..."
        rm -f "$RECORD" "$CONFIG"
        kind create cluster --name "$CLUSTER" --kubeconfig "$CONFIG" --wait 60s
        if ! ca=$(authority); then
            echo "  Cannot record cluster '$CLUSTER', so down will leave it." >&2
            exit 1
        fi
        echo "$ca" >"$RECORD"
    fi

    kc create namespace "$NAMESPACE" --dry-run=client -o yaml | kc apply -f -
    kc apply -f tests/integration/crd.yaml
    kc wait --for=condition=Established --timeout=60s -f tests/integration/crd.yaml
    kc apply -f tests/integration/fixtures.yaml
    kc -n "$NAMESPACE" rollout status deployment/web --timeout=60s
}

# delete_created deletes the cluster only if it still is the one that up created.
# The record stays until then, so that a later down can still delete it.
delete_created() {
    local ca
    if [ ! -e "$RECORD" ]; then
        # Without a record, nothing here says whether the cluster exists.
        echo "  No record that integration-cluster-up created cluster '$CLUSTER'."
        echo "  If it exists, it is left. To delete it yourself: kind delete cluster --name $CLUSTER"
        return
    fi
    if ! cluster_exists; then
        echo "  Cluster '$CLUSTER' that integration-cluster-up created is not there."
        return
    fi
    export_kubeconfig
    if ! ca=$(authority); then
        echo "  Cannot read the certificate authority of cluster '$CLUSTER', leaving it." >&2
        exit 1
    fi
    if [ "$ca" != "$(cat "$RECORD")" ]; then
        echo "  Cluster '$CLUSTER' is not the one that integration-cluster-up created, leaving it."
        return
    fi
    kind delete cluster --name "$CLUSTER" --kubeconfig "$CONFIG"
    rm -f "$RECORD"
}

down() {
    delete_created
    # Only what up and the test write. The folder goes once it is empty.
    rm -rf "$DIR/cache"
    rm -f "$BINARY" "$CONFIG"
    rmdir "$DIR" 2>/dev/null || true
}

case "${1:-}" in
    up) up ;;
    down) down ;;
    *)
        echo "usage: $0 up|down" >&2
        exit 2
        ;;
esac
