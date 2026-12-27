#!/usr/bin/env bash
# Tests the integration targets of the Makefile, cluster.sh, cluster_test.sh and
# the targets that delete, with stubs of kind, kubectl, docker, go and the
# cartographer binary. No real cluster is in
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
# A second worktree of the repository.
REPO2="$TMP_DIR/repo2"
DEV_HOME="$TMP_DIR/home"
DEV_CONFIG="$DEV_HOME/.kube/config"
PRIVATE_CONFIG="$REPO/build/integration-test/kubeconfig"
CLUSTER=cartographer-integration
RECORD="$REPO/build/integration-test/created-$CLUSTER"
MISSING_CLASS="cartographer-test/Widget.example.com/loose -> WidgetClass.example.com/missing (className): not in input"
RC=0
OUT=""
FAIL=0

# ---------- stubs ----------

mkdir -p "$STUBS" "$TMP_DIR/tmp" "$REPO/tests/integration"

# The kind stub does to a kubeconfig what kind does: without --kubeconfig, it
# writes to the one of the environment, and every cluster that it creates gets a
# certificate authority of its own.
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
new_ca() {
    n=$(($(cat "$STATE/serial" 2>/dev/null || echo 0) + 1))
    echo "$n" >"$STATE/serial"
    echo "authority-$n" >"$STATE/ca-$name"
}
write_config() {
    echo "context: kind-$name" >"$config"
    [ -e "$STATE/no-ca" ] || echo "    certificate-authority-data: $(cat "$STATE/ca-$name")" >>"$config"
}
case "$verb" in
    "get clusters")
        [ ! -e "$STATE/fail-get" ] || exit 1
        cat "$STATE/clusters"
        ;;
    "create cluster")
        [ ! -e "$STATE/fail-create" ] || exit 1
        echo "$name" >>"$STATE/clusters"
        new_ca
        write_config
        ;;
    "export kubeconfig")
        [ ! -e "$STATE/fail-export" ] || exit 1
        grep -qx -- "$name" "$STATE/clusters" || exit 1
        [ -e "$STATE/ca-$name" ] || new_ca
        write_config
        ;;
    "delete cluster")
        [ ! -e "$STATE/fail-delete" ] || exit 1
        grep -vx -- "$name" "$STATE/clusters" >"$STATE/left"
        mv "$STATE/left" "$STATE/clusters"
        rm -f "$STATE/ca-$name"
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
[ "$1" = build ]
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

# Writes the stub binary wherever -o of the last `go build` says.
cat >"$STUBS/go" <<'EOF'
#!/bin/sh
[ "$1" != env ] || { echo arm64; exit 0; }
[ "$1" = build ] || exit 1
while [ $# -gt 1 ] && [ "$1" != -o ]; do shift; done
[ "$1" = -o ] && cp "$(dirname "$0")/cartographer" "$2"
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

cp "$SRC_DIR/Makefile" "$SRC_DIR/LICENSE" "$SRC_DIR/NOTICE" "$REPO/"
cp "$SRC_DIR"/tests/integration/*.yaml "$SRC_DIR"/tests/integration/*.sh "$REPO/tests/integration/"
cp "$SRC_DIR/tests/integration/cluster_test.sh" "$REPO/tests/integration/script.sh"
# The Makefile cases run this in the place of cluster_test.sh.
cat >"$REPO/tests/integration/cluster_test.sh" <<'EOF'
#!/bin/sh
echo "tests | context=$INTEGRATION_CONTEXT" >>"$STATE/calls"
[ ! -e "$STATE/fail-test" ]
EOF
chmod +x "$REPO/tests/integration"/*.sh
cp -R "$REPO" "$REPO2"

# ---------- helpers ----------

# start NAME [CLUSTER...] begins a case with these clusters and no build folder.
start() {
    echo "$1"
    shift
    rm -rf "$STATE" "$REPO/build" "$REPO2/build" "$DEV_HOME"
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

# given HOW NAME=VALUE ARG... runs make with the variable on its command line, or
# in its environment with -e.
given() {
    local how="$1" setting="$2"
    shift 2
    if [ "$how" = "on the command line" ]; then
        mk "$@" "$setting"
    else
        run env "$setting" make -e -C "$REPO" "$@"
    fi
}

# outside VERB... is someone else's kind, outside make. It leaves no calls behind.
outside() {
    sandbox kind "$@" --name "$CLUSTER" --kubeconfig "$TMP_DIR/outside-kubeconfig"
    : >"$STATE/calls"
}

# replace_cluster deletes the cluster and creates another of its name.
replace_cluster() {
    outside delete cluster
    outside create cluster
}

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
is "does not say that it left a cluster" not printed "leaving it"
is "says what becomes of one that exists" printed "If it exists, it is left"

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
is "says what becomes of the cluster" printed "If it exists, it is left"
is "says that it has no record" printed "No record that integration-cluster-up created"
is "leaves the developer's kubeconfig" developer_untouched

start "down with no cluster at all"
mk integration-cluster-down
is "succeeds" succeeded
is "does not say that it left a cluster" not printed "leaving it"
is "says what becomes of one that exists" printed "If it exists, it is left"
is "deletes nothing" not deleted

start "down after clean removed the record"
mk integration-cluster-up
mk clean
mk integration-cluster-down
is "succeeds" succeeded
is "keeps the cluster" cluster "$CLUSTER"
is "deletes nothing" not deleted
is "says that it has no record" printed "No record that integration-cluster-up created"
is "gives the command to delete it" printed "kind delete cluster --name $CLUSTER"

start "a link to the developer's kubeconfig in the private one's place" "$CLUSTER"
mkdir -p "$(dirname "$PRIVATE_CONFIG")"
ln -s "$DEV_CONFIG" "$PRIVATE_CONFIG"
mk integration-cluster-up
is "succeeds" succeeded
is "leaves the developer's kubeconfig" developer_untouched
is "replaces the link" not test -L "$PRIVATE_CONFIG"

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
is "still deletes the cluster that up created" not cluster "$CLUSTER"

start "up fails after the cluster it created is gone"
mk integration-cluster-up
: >"$STATE/clusters"
touch "$STATE/fail-create"
mk integration-cluster-up
is "fails" not succeeded
rm "$STATE/fail-create"
outside create cluster
mk integration-cluster-down
is "keeps a cluster made since" cluster "$CLUSTER"
is "deletes nothing" not deleted

# ---------- the identity of the cluster ----------

start "another cluster of the name replaces the one that up created"
mk integration-cluster-up
cp "$STATE/ca-$CLUSTER" "$TMP_DIR/first-ca"
replace_cluster
mk integration-cluster-down
is "succeeds" succeeded
is "keeps the other cluster" cluster "$CLUSTER"
is "deletes nothing" not deleted
is "says that it is another one" printed "is not the one"
is "keeps the record" test -e "$RECORD"
is "removes the kubeconfig of the other one" not test -e "$PRIVATE_CONFIG"
# The record still names the first one, as when DOCKER_HOST is pointed back.
cp "$TMP_DIR/first-ca" "$STATE/ca-$CLUSTER"
mk integration-cluster-down
is "deletes the cluster once it is back" not cluster "$CLUSTER"
is "removes the build folder then" not test -e "$REPO/build/integration-test"

start "up reuses a cluster that replaced the one it created"
mk integration-cluster-up
replace_cluster
mk integration-cluster-up
is "reuses it" printed "reusing"
mk integration-cluster-down
is "succeeds" succeeded
is "keeps it" cluster "$CLUSTER"
is "deletes nothing" not deleted

start "a second worktree makes a cluster of the name"
mk integration-cluster-up
outside delete cluster
run make -C "$REPO2" integration-cluster-up
mk integration-cluster-down
is "keeps the cluster of the second worktree" cluster "$CLUSTER"
run make -C "$REPO2" integration-cluster-down
is "lets the second worktree delete it" not cluster "$CLUSTER"

start "the cluster that up created is removed outside make"
mk integration-cluster-up
outside delete cluster
mk integration-cluster-down
is "succeeds" succeeded
is "deletes nothing" not deleted
is "says that it is gone" printed "is not there"

start "the identity of the cluster cannot be read"
mk integration-cluster-up
touch "$STATE/fail-export"
mk integration-cluster-down
is "fails" not succeeded
is "deletes nothing" not deleted
rm "$STATE/fail-export"
mk integration-cluster-down
is "deletes the cluster when it can be read" not cluster "$CLUSTER"

start "a kubeconfig without a certificate authority"
mk integration-cluster-up
touch "$STATE/no-ca"
mk integration-cluster-down
is "fails" not succeeded
is "deletes nothing" not deleted

start "a new cluster whose certificate authority cannot be read"
touch "$STATE/no-ca"
mk integration-test
is "fails" not succeeded
is "says that down will leave it" printed "down will leave it"
is "deletes nothing" not deleted
is "records nothing" not test -e "$RECORD"

start "a cluster with a longer name exists" "$CLUSTER-2"
mk integration-test
is "succeeds" succeeded
is "does not take it for its own" called "create cluster --name $CLUSTER "
is "keeps it" cluster "$CLUSTER-2"
is "deletes its own" not cluster "$CLUSTER"

start "only a cluster with a longer name is left"
mk integration-cluster-up
outside delete cluster
echo "$CLUSTER-2" >"$STATE/clusters"
mk integration-cluster-down
is "succeeds" succeeded
is "says that its own is gone" printed "is not there"
is "deletes nothing" not deleted

# ---------- linked folders ----------

# snapshot DIR prints every file under it with a checksum.
snapshot() {
    (cd "$1" && find . -type f -exec cksum {} + | sort -k 3)
}

# start_linked NAME LINK begins a case where LINK is a link to a folder elsewhere
# that holds files of the names that down removes. LINKED is the folder that
# stands for build/integration-test.
start_linked() {
    local link="$2" elsewhere="$TMP_DIR/elsewhere"
    start "$1" "$CLUSTER"
    rm -rf "$elsewhere"
    LINKED="$elsewhere"
    [ "$link" != "$REPO/build" ] || LINKED="$elsewhere/integration-test"
    mkdir -p "$LINKED/cache" "$(dirname "$link")"
    echo "theirs" >"$LINKED/cache/entry"
    echo "theirs" >"$LINKED/cartographer"
    echo "theirs" >"$LINKED/kubeconfig"
    ln -s "$elsewhere" "$link"
    BEFORE=$(snapshot "$elsewhere")
}

unchanged() { [ "$(snapshot "$TMP_DIR/elsewhere")" = "$BEFORE" ]; }

for link in "$REPO/build" "$REPO/build/integration-test"; do
    name="${link#"$REPO"/}"
    for target in integration-cluster-up integration-cluster-down integration-test; do
        start_linked "$name is a link, $target" "$link"
        mk "$target"
        is "fails" not succeeded
        is "says which folder is a link" printed "'$link' is a symlink"
        is "leaves the linked folder as it was" unchanged
        is "calls nothing" not test -s "$STATE/calls"
    done

    start_linked "$name is a link, clean" "$link"
    mk clean
    is "succeeds" succeeded
    is "leaves the linked folder as it was" unchanged
    is "removes the build folder" not test -e "$REPO/build"
done

# ---------- variables ----------

# Every one of these points a target at something of the developer's.
for how in "on the command line" "from the environment with -e"; do
    start "INTEGRATION_DIR $how, down"
    given "$how" "INTEGRATION_DIR=$DEV_HOME/.kube" integration-cluster-down
    is "leaves the developer's kubeconfig" developer_untouched

    start "INTEGRATION_DIR $how, integration-test"
    given "$how" "INTEGRATION_DIR=$DEV_HOME/.kube" integration-test
    is "succeeds" succeeded
    is "leaves the developer's kubeconfig" developer_untouched

    start "INTEGRATION_KUBECONFIG $how"
    given "$how" "INTEGRATION_KUBECONFIG=$DEV_CONFIG" integration-test
    is "leaves the developer's kubeconfig" developer_untouched
    is "uses the private kubeconfig" private_only

    start "INTEGRATION_MARKER $how, down" "$CLUSTER"
    given "$how" "INTEGRATION_MARKER=$DEV_CONFIG" integration-cluster-down
    is "keeps the cluster" cluster "$CLUSTER"
    is "leaves the developer's kubeconfig" developer_untouched

    start "INTEGRATION_MARKER $how, up"
    given "$how" "INTEGRATION_MARKER=$DEV_CONFIG" integration-cluster-up
    is "leaves the developer's kubeconfig" developer_untouched

    start "INTEGRATION_BINARY $how"
    given "$how" "INTEGRATION_BINARY=$DEV_CONFIG" integration-cluster-up
    is "leaves the developer's kubeconfig" developer_untouched

    start "INTEGRATION_KUBECTL $how"
    given "$how" "INTEGRATION_KUBECTL=kubectl" integration-test
    is "leaves the developer's kubeconfig alone" private_only
    is "keeps kubectl away from ~/.kube" kubectl_private

    start "INTEGRATION_CLUSTER $how" other
    given "$how" "INTEGRATION_CLUSTER=other" integration-test
    is "succeeds" succeeded
    is "reads and changes no other cluster" not called "other"
    is "keeps the other cluster" cluster other

    start "CURDIR $how"
    given "$how" "CURDIR=$DEV_HOME" integration-cluster-up
    is "uses the private kubeconfig" private_only
    is "writes nothing in the developer's home" not test -e "$DEV_HOME/build"

    start "BUILD_DIR $how, clean"
    mkdir -p "$REPO/build/linux"
    given "$how" "BUILD_DIR=$DEV_HOME/.kube" clean
    is "succeeds" succeeded
    is "leaves the developer's kubeconfig" developer_untouched
    is "removes the build folder" not test -e "$REPO/build"

    for setting in "BUILD_DIR=$DEV_HOME/.kube" "IMAGE_CONTEXT=$DEV_HOME/.kube"; do
        start "${setting%%=*} $how, docker"
        mkdir -p "$REPO/build/docker/stale"
        given "$how" "$setting" docker
        is "succeeds" succeeded
        is "leaves the developer's kubeconfig" developer_untouched
        is "empties the image context" not test -e "$REPO/build/docker/stale"
    done

    start "BINARY_NAME $how, build"
    given "$how" "BINARY_NAME=../../../home/.kube/config" build
    is "succeeds" succeeded
    is "leaves the developer's kubeconfig" developer_untouched
    is "builds under the build folder" test -x "$REPO/build/linux/cartographer"

    # IMAGE_ARCH is a part of the path that docker writes. The first of these
    # leads to the developer's ~/.kube.
    for arch in ../../../../home/.kube linux/arm64 .. "" "amd64 LICENSE"; do
        start "IMAGE_ARCH='$arch' $how, docker"
        mkdir -p "$REPO/build/docker/stale"
        given "$how" "IMAGE_ARCH=$arch" docker
        is "fails" not succeeded
        is "names the variable" printed "IMAGE_ARCH"
        is "builds nothing" not test -s "$STATE/calls"
        is "removes nothing" test -d "$REPO/build/docker/stale"
        is "leaves the developer's kubeconfig" developer_untouched
    done

    start "IMAGE_ARCH=amd64 $how, docker"
    given "$how" "IMAGE_ARCH=amd64" docker
    is "succeeds" succeeded
    is "builds for that platform" called "--platform linux/amd64"
    is "puts the binary in its folder" test -x "$REPO/build/docker/linux/amd64/cartographer"
done

start "docker for the host"
mk docker
is "succeeds" succeeded
is "builds for the host's platform" called "--platform linux/arm64"
is "puts the binary in its folder" test -x "$REPO/build/docker/linux/arm64/cartographer"

start "the names that cluster.sh uses, in the environment" other
run env DIR="$DEV_HOME/.kube" CONFIG="$DEV_CONFIG" RECORD="$DEV_CONFIG" BINARY="$DEV_CONFIG" \
    CLUSTER=other CONTEXT=developer make -C "$REPO" integration-test
is "succeeds" succeeded
is "leaves the developer's kubeconfig" developer_untouched
is "uses the private kubeconfig" private_only
is "keeps the other cluster" cluster other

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
