#!/usr/bin/env bash
# Runs pins.sh on small workflows, each with one thing right or wrong. The
# release.yml of a case is always the base; its ci.yml differs.
# Usage: ./tests/ci/pins_test.sh

set -euo pipefail

PINS="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/pins.sh"
TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/pins-test-XXXXXX")
# bash 3.2 exits 0 after an unbound variable when an EXIT trap is set.
FINISHED=0
cleanup() {
    local rc=$?
    rm -rf "$TMP_DIR"
    [ "$FINISHED$rc" != 00 ] || rc=1
    exit "$rc"
}
trap cleanup EXIT

mkdir -p "$TMP_DIR/tests/ci" "$TMP_DIR/.github/workflows"
cp "$PINS" "$TMP_DIR/tests/ci/pins.sh"

# workflow prints a workflow whose GoReleaser step is read from stdin.
workflow() {
    cat <<'EOF'
name: x
on:
  push:
    branches:
      - main
jobs:
  build:
    runs-on: ubuntu
    steps:
EOF
    cat
    cat <<'EOF'
      - name: QEMU
        uses: docker/setup-qemu-action@bbb # v4
        with:
          image: binfmt@sha256:1
      - name: Buildx
        uses: docker/setup-buildx-action@ccc # v4
        with:
          driver-opts: image=buildkit@sha256:2
EOF
}

# step prints the GoReleaser step of the base workflow.
step() {
    cat <<'EOF'
      - name: Release
        uses: goreleaser/goreleaser-action@aaa # v7
        with:
          version: v2
          args: check
EOF
}

# expect NAME MESSAGE runs pins.sh on the ci.yml read from stdin. An empty MESSAGE
# means that the pins pass; any other one has to be in the output of a failure.
expect() {
    local name="$1" message="$2" out rc=0
    cat >"$TMP_DIR/.github/workflows/ci.yml"
    out=$(bash "$TMP_DIR/tests/ci/pins.sh" 2>&1) || rc=$?
    if [ -z "$message" ] && [ "$rc" -eq 0 ]; then
        printf 'PASS: %s\n' "$name"
    elif [ -n "$message" ] && [ "$rc" -eq 1 ] && grep -qF -- "$message" <<<"$out"; then
        printf 'PASS: %s\n' "$name"
    else
        printf 'FAIL: %s: exit %s\n%s\n' "$name" "$rc" "$out"
        # A file, because each case runs in a subshell of its pipeline.
        echo "$name" >>"$TMP_DIR/failed"
    fi
}

step | workflow >"$TMP_DIR/.github/workflows/release.yml"

DIFFER="pins: GoReleaser version: the values differ"
MISSING="pins: GoReleaser version: not found in .github/workflows/ci.yml"
UNREAD="pins: GoReleaser version: cannot read a line of .github/workflows/ci.yml"

# ---------- pins that pass ----------

step | workflow | expect "equal pins" ""

workflow <<'EOF' | expect "uses first, with before uses" ""
      - uses: goreleaser/goreleaser-action@aaa # v7
        with:
          version: v2
      - with:
          version: v2
        uses: goreleaser/goreleaser-action@aaa # v7
EOF

step | workflow | awk 'seen { sub(/^  /, "") } /steps:/ { seen = 1 } { print }' |
    expect "steps at the indent of their key" ""

workflow <<'EOF' | expect "the same key at other depths" ""
      - name: Release
        uses: goreleaser/goreleaser-action@aaa # v7
        with:
          version: v2
          args: |
            version: v9
        env:
          version: v9
          image: other
          driver-opts: other
EOF

# ---------- a key at the wrong depth ----------

workflow <<'EOF' | expect "version under env" "$MISSING"
      - uses: goreleaser/goreleaser-action@aaa # v7
        env:
          version: v2
EOF

workflow <<'EOF' | expect "version as a key of the step" "$MISSING"
      - uses: goreleaser/goreleaser-action@aaa # v7
        version: v2
EOF

workflow <<'EOF' | expect "version in a block scalar of with" "$MISSING"
      - uses: goreleaser/goreleaser-action@aaa # v7
        with:
          args: |
            version: v2
EOF

workflow <<'EOF' | expect "version a level below with" "$MISSING"
      - uses: goreleaser/goreleaser-action@aaa # v7
        with:
          nested:
            version: v2
EOF

workflow <<'EOF' | expect "with under env" "$MISSING"
      - uses: goreleaser/goreleaser-action@aaa # v7
        env:
          with:
            version: v2
EOF

{
        step
        cat <<'EOF'
      - run: |
          uses: goreleaser/goreleaser-action@aaa # v7
          with:
            version: v2
EOF
} | workflow | expect "uses in a run script" "$UNREAD"

step | workflow | awk '/runs-on:/ {
        print "    strategy:\n      matrix:\n        include:"
        print "          - uses: goreleaser/goreleaser-action@aaa # v7"
    } { print }' |
    expect "uses in a matrix, not in a step" "$UNREAD"

# ---------- other failures ----------

step | workflow | sed 's/version: v2/version: v3/' | expect "another version" "$DIFFER"

step | workflow | sed 's/@aaa/@ddd/' |
    expect "another action commit" "pins: GoReleaser action: the values differ"

step | workflow | sed 's/binfmt@sha256:1/binfmt@sha256:3/' |
    expect "another binfmt image" "pins: binfmt image: the values differ"

step | workflow | sed 's/buildkit@sha256:2/buildkit@sha256:3/' |
    expect "another buildkit image" "pins: buildkit image: the values differ"

workflow </dev/null | expect "no step uses the action" "$MISSING"

workflow <<'EOF' | expect "version as a block scalar" "$MISSING"
      - uses: goreleaser/goreleaser-action@aaa # v7
        with:
          version: |
            v2
EOF

workflow <<'EOF' | expect "a step in flow style" "$UNREAD"
      - {uses: goreleaser/goreleaser-action@aaa, with: {version: v2}}
EOF

{
        step
        echo '      - uses: GoReleaser/goreleaser-action@aaa'
} | workflow | expect "the action in another case" "$UNREAD"

FINISHED=1
if [ -e "$TMP_DIR/failed" ]; then
    printf '%s case(s) failed.\n' "$(wc -l <"$TMP_DIR/failed" | tr -d ' ')"
    exit 1
fi
echo "All cases of pins.sh passed."
