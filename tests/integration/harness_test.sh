#!/usr/bin/env bash
# Tests the integration targets of the Makefile and cluster_test.sh with stubs of
# kind, kubectl, docker, go and the cartographer binary. No real cluster is in
# reach: every case runs in a scratch copy of the repository, in an empty
# environment, with the stubs first on PATH.
# Usage: ./tests/integration/harness_test.sh

set -euo pipefail

SRC_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/integration-harness-XXXXXX")
# bash 3.2 exits 0 after an unbound variable when an EXIT trap is set.
FINISHED=0
cleanup() {
    local rc=$?
    rm -rf "$TMP_DIR"
    [ "$FINISHED$rc" != 00 ] || rc=1
    exit "$rc"
}
trap cleanup EXIT
# make sees its folder with links resolved.
TMP_DIR=$(cd "$TMP_DIR" && pwd -P)

STUBS="$TMP_DIR/stubs"
STATE="$TMP_DIR/state"
REPO="$TMP_DIR/repo"
DEV_HOME="$TMP_DIR/home"
DEV_CONFIG="$DEV_HOME/.kube/config"
PRIVATE_CONFIG="$REPO/build/integration-test/kubeconfig"
CLUSTER=cartographer-integration
MISSING_CLASS="cartographer-test/Widget.example.com/loose -> WidgetClass.example.com/missing (className): not in input"
RC=0
OUT=""
FAIL=0

# ---------- stubs ----------

mkdir -p "$STUBS" "$TMP_DIR/tmp" "$REPO/tests/integration"

# The kind stub does to a kubeconfig what kind does: without --kubeconfig, it
# writes to the one of the environment.
cat >"$STUBS/kind" <<'EOF'
#!/bin/sh
verb="$1 $2"
args="$*"
name=""
config="${KUBECONFIG:-$HOME/.kube/config}"
while [ $# -gt 0 ]; do
    case "$1" in
        --name) name="$2" ;;
        --kubeconfig) config="$2" ;;
    esac
    shift
done
echo "kind $config | $args" >>"$STATE/calls"
case "$verb" in
    "get clusters")
        [ ! -e "$STATE/fail-get" ] || exit 1
        cat "$STATE/clusters"
        ;;
    "create cluster")
        [ ! -e "$STATE/fail-create" ] || exit 1
        echo "$name" >>"$STATE/clusters"
        echo "context: kind-$name" >"$config"
        ;;
    "export kubeconfig") echo "context: kind-$name" >"$config" ;;
    "delete cluster")
        [ ! -e "$STATE/fail-delete" ] || exit 1
        grep -vx -- "$name" "$STATE/clusters" >"$STATE/left"
        mv "$STATE/left" "$STATE/clusters"
        echo "deleted: kind-$name" >"$config"
        ;;
    *) exit 2 ;;
esac
EOF

cat >"$STUBS/kubectl" <<'EOF'
#!/bin/sh
args="$*"
config="${KUBECONFIG:-$HOME/.kube/config}"
context=""
cache="$HOME/.kube/cache"
while [ $# -gt 0 ]; do
    case "$1" in
        --kubeconfig) config="$2" ;;
        --context) context="$2" ;;
        --cache-dir) cache="$2" ;;
    esac
    shift
done
echo "kubectl $config | cache=$cache kuberc=${KUBERC:-on} $args" >>"$STATE/calls"
grep -qx "context: $context" "$config" || exit 1
if [ -e "$STATE/fail-kubectl" ]; then
    case "$args" in *"$(cat "$STATE/fail-kubectl")"*) exit 1 ;; esac
fi
EOF

cat >"$STUBS/docker" <<'EOF'
#!/bin/sh
echo "docker | $*" >>"$STATE/calls"
exit 1
EOF

cat >"$STUBS/cartographer" <<'EOF'
#!/bin/sh
echo "cartographer ${KUBECONFIG:-$HOME/.kube/config} | home=$HOME $*" >>"$STATE/calls"
case " $* " in
    *" check "*)
        cat "$STATE/check-out" 2>/dev/null
        echo "warning from check" >&2
        exit 1
        ;;
esac
EOF

cat >"$STUBS/go" <<EOF
#!/bin/sh
[ "\$1 \$2" = "build -o" ] && cp "$STUBS/cartographer" "\$3"
EOF
chmod +x "$STUBS"/*

# sandbox COMMAND... runs it with nothing of the caller's environment.
sandbox() {
    env -i PATH="$STUBS:/usr/bin:/bin" HOME="$DEV_HOME" KUBECONFIG="$DEV_CONFIG" \
        TMPDIR="$TMP_DIR/tmp" STATE="$STATE" "$@"
}

# Nothing may run before the stubs are known to be what a shell and make reach.
for tool in kind kubectl docker go; do
    in_shell=$(sandbox /bin/sh -c "command -v $tool") || in_shell=""
    in_make=$(printf 'all:\n\t@command -v %s;\n' "$tool" | sandbox make -s -f -) || in_make=""
    if [ "$in_shell" != "$STUBS/$tool" ] || [ "$in_make" != "$STUBS/$tool" ]; then
        echo "harness: $tool is '$in_shell' in a shell and '$in_make' in make, not the stub" >&2
        exit 1
    fi
done

cp "$SRC_DIR/Makefile" "$REPO/Makefile"
cp "$SRC_DIR"/tests/integration/*.yaml "$REPO/tests/integration/"
cp "$SRC_DIR/tests/integration/cluster_test.sh" "$REPO/tests/integration/script.sh"
# The Makefile cases run this in the place of cluster_test.sh.
cat >"$REPO/tests/integration/cluster_test.sh" <<'EOF'
#!/bin/sh
echo "tests | context=$INTEGRATION_CONTEXT" >>"$STATE/calls"
[ ! -e "$STATE/fail-test" ]
EOF
chmod +x "$REPO/tests/integration"/*.sh

# ---------- helpers ----------

# start NAME [CLUSTER...] begins a case with these clusters and no build folder.
start() {
    echo "$1"
    shift
    rm -rf "$STATE" "$REPO/build" "$DEV_HOME"
    mkdir -p "$STATE" "$(dirname "$DEV_CONFIG")"
    echo "context: developer" >"$DEV_CONFIG"
    : >"$STATE/calls"
    : >"$STATE/clusters"
    [ $# -eq 0 ] || printf '%s\n' "$@" >"$STATE/clusters"
}

run() {
    RC=0
    OUT=$(sandbox "$@" 2>&1) || RC=$?
}

mk() { run make -C "$REPO" "$@"; }

# is LABEL COMMAND... passes when the command does.
is() {
    local label="$1"
    shift
    if "$@"; then
        echo "  PASS: $label"
        return
    fi
    echo "  FAIL: $label (exit $RC)"
    printf '%s\n' "$OUT" | sed 's/^/    output: /'
    sed 's/^/    call: /' "$STATE/calls"
    FAIL=$((FAIL + 1))
}

not() { ! "$@"; }
succeeded() { [ "$RC" -eq 0 ]; }
called() { grep -qF -- "$1" "$STATE/calls"; }
printed() { grep -qF -- "$1" <<<"$OUT"; }
cluster() { grep -qx -- "$1" "$STATE/clusters"; }
deleted() { called "delete cluster"; }

# The developer's kubeconfig is as start left it, and nothing is beside it.
developer_untouched() {
    [ "$(cat "$DEV_CONFIG")" = "context: developer" ] && [ "$(ls -A "$DEV_HOME/.kube")" = config ]
}

# Every call that could read or write a kubeconfig names the private one.
private_only() {
    local others
    others=$(grep -E '^(kind|kubectl|cartographer) ' "$STATE/calls" |
        grep -vF -- " | get clusters" | grep -vF -- " $PRIVATE_CONFIG | " || true)
    [ -z "$others" ]
}

# kubectl reads no preferences file and writes its cache under the build folder.
kubectl_private() {
    local others
    others=$(grep '^kubectl ' "$STATE/calls" |
        grep -vF -- "| cache=$REPO/build/integration-test/cache kuberc=off " || true)
    [ -z "$others" ]
}

# ---------- the Makefile ----------

start "a cluster that did not exist"
mk integration-test
is "succeeds" succeeded
is "creates the cluster" called "create cluster --name $CLUSTER"
is "runs the tests on its context" called "tests | context=kind-$CLUSTER"
is "deletes the cluster" not cluster "$CLUSTER"
is "removes the build folder" not test -e "$REPO/build/integration-test"
is "leaves the developer's kubeconfig" developer_untouched
is "uses the private kubeconfig" private_only
is "keeps kubectl away from ~/.kube" kubectl_private

start "a cluster that existed" "$CLUSTER"
mk integration-test
is "succeeds" succeeded
is "does not create it" not called "create cluster"
is "writes its context to the private kubeconfig" called "export kubeconfig --name $CLUSTER"
is "does not delete it" not deleted
is "leaves the developer's kubeconfig" developer_untouched
is "uses the private kubeconfig" private_only
is "keeps kubectl away from ~/.kube" kubectl_private

start "KUBECONFIG given to make"
mk integration-test KUBECONFIG="$DEV_CONFIG"
is "succeeds" succeeded
is "leaves the developer's kubeconfig" developer_untouched
is "uses the private kubeconfig" private_only

start "setup fails on a new cluster"
echo "rollout status" >"$STATE/fail-kubectl"
mk integration-test
is "fails" not succeeded
is "does not run the tests" not called "tests |"
is "deletes the cluster" not cluster "$CLUSTER"
is "leaves the developer's kubeconfig" developer_untouched

start "setup fails on a cluster that existed" "$CLUSTER"
echo "rollout status" >"$STATE/fail-kubectl"
mk integration-test
is "fails" not succeeded
is "does not delete it" not deleted

start "the cluster cannot be created"
touch "$STATE/fail-create"
mk integration-test
is "fails" not succeeded
is "deletes nothing" not deleted

start "the clusters cannot be listed" "$CLUSTER"
touch "$STATE/fail-get"
mk integration-test
is "fails" not succeeded
is "creates nothing" not called "create cluster"
is "deletes nothing" not deleted

start "the tests fail"
touch "$STATE/fail-test"
mk integration-test
is "fails" not succeeded
is "deletes the cluster" not cluster "$CLUSTER"

start "the delete fails after tests that pass"
touch "$STATE/fail-delete"
mk integration-test
is "fails" not succeeded
is "tried to delete" deleted
mk integration-cluster-down
is "fails again on down" not succeeded
rm "$STATE/fail-delete"
mk integration-cluster-down
is "succeeds when the delete works" succeeded
is "deletes the cluster" not cluster "$CLUSTER"

start "down with no up before it" "$CLUSTER"
mk integration-cluster-down
is "succeeds" succeeded
is "keeps the cluster" cluster "$CLUSTER"
is "deletes nothing" not deleted
is "says that it left the cluster" printed "leaving it"
is "leaves the developer's kubeconfig" developer_untouched

start "up twice, then down"
mk integration-cluster-up
mk integration-cluster-up
is "reuses the cluster" printed "reusing"
mk integration-cluster-down
is "succeeds" succeeded
is "deletes the cluster that up created" not cluster "$CLUSTER"
is "uses the private kubeconfig" private_only

start "down names another cluster than up did" other
mk integration-cluster-up
mk integration-cluster-down INTEGRATION_CLUSTER=other
is "keeps the other cluster" cluster other
is "deletes nothing" not deleted

start "up fails after the cluster it created is gone"
mk integration-cluster-up
: >"$STATE/clusters"
touch "$STATE/fail-create"
mk integration-cluster-up
is "fails" not succeeded
echo "$CLUSTER" >"$STATE/clusters"
mk integration-cluster-down
is "keeps a cluster made since" cluster "$CLUSTER"
is "deletes nothing" not deleted

start "a dry run" "$CLUSTER"
mk -n integration-test
is "succeeds" succeeded
is "calls nothing" not test -s "$STATE/calls"

# ---------- cluster_test.sh ----------

SCRIPT="$REPO/tests/integration/script.sh"

# start_script NAME begins a case with the binary and kubeconfig that up leaves.
start_script() {
    start "$1"
    mkdir -p "$(dirname "$PRIVATE_CONFIG")"
    cp "$STUBS/cartographer" "$REPO/build/integration-test/cartographer"
    echo "context: kind-$CLUSTER" >"$PRIVATE_CONFIG"
}

start_script "cluster_test.sh with the developer's KUBECONFIG set"
run "$SCRIPT"
is "fails on the answers of the stub" not succeeded
is "reads the cluster" called "analyze --cluster --context kind-$CLUSTER"
is "uses the private kubeconfig" private_only
# A .cartographer.yaml there can name a kubeconfig, which would win over KUBECONFIG.
is "hides the developer's home from the binary" not called "home=$DEV_HOME "
is "prints what a failed check wrote to stderr" printed "warning from check"
# BSD mktemp leaves the XXXXXX of a template as written when a suffix follows.
is "gets a temporary folder with a random name" not called "XXXXXX"
is "removes its temporary folder" test -z "$(ls -A "$TMP_DIR/tmp")"

start_script "cluster_test.sh with a check that finds what it should"
echo "$MISSING_CLASS" >"$STATE/check-out"
run "$SCRIPT"
is "passes the check" printed "PASS: check finds the missing WidgetClass"
is "keeps the check's stderr to itself" not printed "warning from check"

start_script "cluster_test.sh without the private kubeconfig"
rm "$PRIVATE_CONFIG"
run "$SCRIPT"
is "fails" not succeeded
is "reads no cluster" not called "cartographer "
is "says how to make it" printed "integration-cluster-up"

FINISHED=1
if [ "$FAIL" -gt 0 ]; then
    echo "$FAIL assertion(s) failed."
    exit 1
fi
echo "All cases of the integration harness passed."
