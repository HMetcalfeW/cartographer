#!/usr/bin/env bash
# Smoke test of the container image. It pushes nothing.
# Usage: ./tests/image/smoke.sh IMAGE VERSION

set -euo pipefail

usage="usage: smoke.sh IMAGE VERSION"
IMAGE="${1:?$usage}"
VERSION="${2:?$usage}"

PREFIX="cartographer-smoke-$$"
# A user that the image knows nothing about.
OTHER_USER="12345:23456"
PASS=0
FAIL=0
RUNS=0
STATUS=0
WORK="$(mktemp -d "${TMPDIR:-/tmp}/cartographer-smoke.XXXXXX")"

cleanup() {
    local i=1
    while [ "$i" -le "$RUNS" ]; do
        docker rm -f "$PREFIX-$i" >/dev/null 2>&1 || true
        i=$((i + 1))
    done
    rm -rf "$WORK"
}
trap cleanup EXIT

# ---------- helpers ----------

pass() {
    printf '  PASS: %s\n' "$1"
    PASS=$((PASS + 1))
}

fail() {
    printf '  FAIL: %s: %s\n' "$1" "$2"
    sed 's/^/        stderr: /' "$WORK/err"
    FAIL=$((FAIL + 1))
}

# Runs a container, and leaves its output in $WORK/out and $WORK/err and its
# exit code in $STATUS.
run() {
    RUNS=$((RUNS + 1))
    STATUS=0
    docker run --rm --name "$PREFIX-$RUNS" "$@" >"$WORK/out" 2>"$WORK/err" || STATUS=$?
}

is_png() {
    [ "$(head -c 8 "$1" | od -An -tx1 | tr -d ' \n')" = "89504e470d0a1a0a" ]
}

is_svg() {
    [ "$(head -c 5 "$1" | od -An -tx1 | tr -d ' \n')" = "3c3f786d6c" ]
}

# expect_image LABEL FORMAT FILE: the last run succeeded, said nothing on
# stderr, and FILE opens like FORMAT.
expect_image() {
    if [ "$STATUS" -ne 0 ]; then
        fail "$1" "exit code $STATUS"
    elif [ -s "$WORK/err" ]; then
        fail "$1" "wrote to stderr"
    elif ! "is_$2" "$3"; then
        fail "$1" "not a $2 file"
    else
        pass "$1"
    fi
}

# ---------- input ----------

cat >"$WORK/missing.yaml" <<'YAML'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      containers:
        - name: web
          image: nginx
          envFrom:
            - secretRef:
                name: web-credentials
YAML

{
    cat "$WORK/missing.yaml"
    cat <<'YAML'
---
apiVersion: v1
kind: Secret
metadata:
  name: web-credentials
YAML
} >"$WORK/complete.yaml"

# ---------- checks ----------

echo "Smoke test of $IMAGE"

user="$(docker image inspect --format '{{.Config.User}}' "$IMAGE")"
: >"$WORK/err"
if [[ "$user" =~ ^[1-9][0-9]*(:[1-9][0-9]*)?$ ]]; then
    pass "the image runs as a numeric user that is not root"
else
    fail "the image runs as a numeric user that is not root" "its user is '$user'"
fi

licenses=/usr/share/licenses/cartographer
run --entrypoint cat "$IMAGE" "$licenses/LICENSE" "$licenses/NOTICE"
if [ "$STATUS" -eq 0 ] && grep -qF "Apache License" "$WORK/out" && grep -qF "Kustomize" "$WORK/out"; then
    pass "its user can read LICENSE and NOTICE"
else
    fail "its user can read LICENSE and NOTICE" "exit code $STATUS"
fi

run "$IMAGE" version
if [ "$STATUS" -eq 0 ] && grep -qF -- "cartographer $VERSION (commit: " "$WORK/out"; then
    pass "version prints $VERSION"
else
    fail "version prints $VERSION" "exit code $STATUS, output '$(cat "$WORK/out")'"
fi

run -i "$IMAGE" analyze - -o dot <"$WORK/complete.yaml"
cp "$WORK/out" "$WORK/graph.dot"

for format in png svg; do
    run -i "$IMAGE" analyze - -o "$format" --out - <"$WORK/complete.yaml"
    expect_image "$format from stdin" "$format" "$WORK/out"

    run -i --user "$OTHER_USER" --read-only "$IMAGE" analyze - -o "$format" --out - <"$WORK/complete.yaml"
    expect_image "$format as another user, read-only" "$format" "$WORK/out"

    # cartographer drops what dot writes to stderr when dot succeeds, so a
    # fontconfig warning shows only when dot runs by itself.
    run -i --entrypoint dot "$IMAGE" "-T$format" <"$WORK/graph.dot"
    expect_image "dot draws $format without a warning" "$format" "$WORK/out"

    run -i --user "$OTHER_USER" --read-only --entrypoint dot "$IMAGE" "-T$format" <"$WORK/graph.dot"
    expect_image "dot draws $format without a warning as another user, read-only" "$format" "$WORK/out"
done

# A relative path, so that the file lands in the image's working directory.
# The user is the caller's, who owns the mounted folder on Linux.
mkdir "$WORK/mount"
run -i --user "$(id -u):$(id -g)" -v "$WORK/mount:/work" "$IMAGE" analyze - --out graph.png <"$WORK/complete.yaml"
expect_image "an output file written to a mount" png "$WORK/mount/graph.png"

run -i "$IMAGE" check - <"$WORK/missing.yaml"
if [ "$STATUS" -eq 1 ] && grep -qF -- "web-credentials" "$WORK/out"; then
    pass "check exits 1 on a missing Secret"
else
    fail "check exits 1 on a missing Secret" "exit code $STATUS, output '$(cat "$WORK/out")'"
fi

run -i "$IMAGE" check - <"$WORK/complete.yaml"
if [ "$STATUS" -eq 0 ]; then
    pass "check exits 0 when the Secret is there"
else
    fail "check exits 0 when the Secret is there" "exit code $STATUS, output '$(cat "$WORK/out")'"
fi

echo "$PASS passed, $FAIL failed."
[ "$FAIL" -eq 0 ]
