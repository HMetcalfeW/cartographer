#!/usr/bin/env bash
# Tests the lint target of the Makefile with a stub of golangci-lint. Every case
# runs in a scratch copy of the repository, in an empty environment, with the
# stub first on PATH.
# Usage: ./tests/ci/lint_test.sh

set -euo pipefail

SRC_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/lint-test-XXXXXX")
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
RC=0
OUT=""
FAIL=0

# ---------- stub ----------

mkdir -p "$STUBS" "$TMP_DIR/tmp" "$REPO"

cat >"$STUBS/golangci-lint" <<'EOF'
#!/bin/sh
set -eu
echo "golangci-lint $*" >>"$STATE/calls"
[ "${1:-}" = custom ] || exit 2
shift
dest=""
while [ $# -gt 0 ]; do
    case "$1" in
        --destination)
            [ $# -ge 2 ] || exit 2
            dest="$2"
            shift 2
            ;;
        --destination=*)
            dest="${1#--destination=}"
            shift
            ;;
        *)
            shift
            ;;
    esac
done
[ -n "$dest" ] || { echo "stub: missing --destination" >&2; exit 2; }
mode="$(cat "$STATE/mode")"
case "$mode" in
    ok)
        cat >"$dest/custom-gcl" <<'BIN'
#!/bin/sh
echo "custom-gcl $*" >>"$STATE/calls"
[ ! -e "$STATE/fail-lint" ]
BIN
        chmod +x "$dest/custom-gcl"
        ;;
    truncate-fail)
        # Simulates golangci-lint custom truncating its output binary before failing.
        : >"$dest/custom-gcl"
        chmod +x "$dest/custom-gcl"
        echo "stub: simulated custom build failure" >&2
        exit 1
        ;;
    empty-exit-zero)
        : >"$dest/custom-gcl"
        chmod +x "$dest/custom-gcl"
        ;;
    nonexec-exit-zero)
        printf '#!/bin/sh\nexit 0\n' >"$dest/custom-gcl"
        chmod 0644 "$dest/custom-gcl"
        ;;
    missing-exit-zero)
        ;;
    *)
        echo "stub: unknown mode '$mode'" >&2
        exit 2
        ;;
esac
EOF
chmod +x "$STUBS/golangci-lint"

# sandbox COMMAND... runs it with nothing of the caller's environment.
sandbox() {
    env -i PATH="$STUBS:/usr/bin:/bin" TMPDIR="$TMP_DIR/tmp" STATE="$STATE" "$@"
}

# Nothing may run before the stub is known to be what a shell and make reach.
in_shell=$(sandbox /bin/sh -c "command -v golangci-lint") || in_shell=""
in_make=$(printf 'all:\n\t@command -v golangci-lint;\n' | sandbox make -s -f -) || in_make=""
if [ "$in_shell" != "$STUBS/golangci-lint" ] || [ "$in_make" != "$STUBS/golangci-lint" ]; then
    echo "lint_test: golangci-lint is '$in_shell' in a shell and '$in_make' in make, not the stub" >&2
    exit 1
fi

cp "$SRC_DIR/Makefile" "$REPO/"

# ---------- helpers ----------

start() {
    echo "$1"
    rm -rf "$STATE" "$REPO/build"
    mkdir -p "$STATE"
    cp "$SRC_DIR/.custom-gcl.yml" "$REPO/.custom-gcl.yml"
    : >"$STATE/calls"
}

run() {
    RC=0
    OUT=$(sandbox "$@" 2>&1) || RC=$?
}

mk() { run make -C "$REPO" "$@"; }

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
installed_binary() { [ -f "$REPO/build/custom-gcl" ] && [ -s "$REPO/build/custom-gcl" ] && [ -x "$REPO/build/custom-gcl" ]; }

no_temp_dirs() {
    local leftovers
    [ -d "$REPO/build" ] || return 0
    leftovers=$(find "$REPO/build" -mindepth 1 -maxdepth 1 -name 'custom-gcl.*')
    [ -z "$leftovers" ]
}

# ---------- cases ----------

start "working custom build installs and reuses build/custom-gcl"
echo ok >"$STATE/mode"
mk lint
is "first lint succeeds" succeeded
is "prints completion message" printed "Linting complete."
is "passes a temporary destination under build/" called "golangci-lint custom --destination build/custom-gcl."
is "installs a non-empty executable binary" installed_binary
is "runs custom-gcl run" called "custom-gcl run"
is "removes temporary build directories" no_temp_dirs

: >"$STATE/calls"
mk lint
is "second lint succeeds" succeeded
is "prints completion message on reuse" printed "Linting complete."
is "reuses cached binary without rebuilding" not called "golangci-lint custom"
is "runs cached custom-gcl run" called "custom-gcl run"

start "truncated failed build leaves no binary and retry also fails until fixed"
echo truncate-fail >"$STATE/mode"
mk lint
is "first lint fails" not succeeded
is "does not print completion message" not printed "Linting complete."
is "leaves no build/custom-gcl behind" not test -e "$REPO/build/custom-gcl"
is "does not run custom-gcl" not called "custom-gcl run"
is "removes temporary build directories" no_temp_dirs

: >"$STATE/calls"
mk lint
is "second lint also fails" not succeeded
is "second lint does not print completion message" not printed "Linting complete."
is "still leaves no build/custom-gcl behind" not test -e "$REPO/build/custom-gcl"
is "still does not run custom-gcl" not called "custom-gcl run"
is "still removes temporary build directories" no_temp_dirs

echo ok >"$STATE/mode"
: >"$STATE/calls"
mk lint
is "subsequent working build succeeds" succeeded
is "prints completion message after recovery" printed "Linting complete."
is "installs a non-empty executable binary" installed_binary
is "runs custom-gcl run after recovery" called "custom-gcl run"
is "removes temporary build directories after recovery" no_temp_dirs

for mode in empty-exit-zero nonexec-exit-zero missing-exit-zero; do
    start "build that exits 0 with invalid output ($mode)"
    echo "$mode" >"$STATE/mode"
    mk lint
    is "fails" not succeeded
    is "does not print completion message" not printed "Linting complete."
    is "leaves no build/custom-gcl behind" not test -e "$REPO/build/custom-gcl"
    is "does not run custom-gcl" not called "custom-gcl run"
    is "removes temporary build directories" no_temp_dirs
done

start "failed rebuild after .custom-gcl.yml changes does not reuse stale binary"
echo ok >"$STATE/mode"
mk lint
touch -t 202001010000 "$REPO/build/custom-gcl"
echo truncate-fail >"$STATE/mode"
: >"$STATE/calls"
mk lint
is "rebuild fails" not succeeded
is "does not run stale custom-gcl" not called "custom-gcl run"
is "removes temporary build directories" no_temp_dirs

: >"$STATE/calls"
mk lint
is "retry still fails instead of running stale binary" not succeeded
is "still does not run stale custom-gcl" not called "custom-gcl run"

echo ok >"$STATE/mode"
: >"$STATE/calls"
mk lint
is "recovery rebuild succeeds" succeeded
is "runs rebuilt custom-gcl" called "custom-gcl run"

: >"$STATE/calls"
mk lint
is "reuses rebuilt binary on next run" succeeded
is "does not rebuild again" not called "golangci-lint custom"

start "pre-existing empty build/custom-gcl fails instead of silently passing"
mkdir -p "$REPO/build"
touch -t 202001010000 "$REPO/.custom-gcl.yml"
: >"$REPO/build/custom-gcl"
chmod +x "$REPO/build/custom-gcl"
mk lint
is "fails on empty binary" not succeeded
is "does not print completion message" not printed "Linting complete."
is "explains that build/custom-gcl is empty" printed "build/custom-gcl is empty"

start "linter failure propagates from custom-gcl run"
echo ok >"$STATE/mode"
touch "$STATE/fail-lint"
mk lint
is "fails when custom-gcl exits non-zero" not succeeded
is "does not print completion message" not printed "Linting complete."
is "ran custom-gcl run" called "custom-gcl run"

start "dry run does not invoke golangci-lint or create build/"
echo ok >"$STATE/mode"
mk -n lint
is "succeeds" succeeded
is "calls nothing" not test -s "$STATE/calls"
is "creates no build directory" not test -e "$REPO/build"

start "BUILD_DIR override cannot redirect custom-gcl"
echo ok >"$STATE/mode"
mk lint BUILD_DIR="$TMP_DIR/outside"
is "succeeds" succeeded
is "writes nothing to overridden BUILD_DIR" not test -e "$TMP_DIR/outside"
is "installs under build/" installed_binary

if ! env -i PATH="/usr/bin:/bin" /bin/sh -c "command -v golangci-lint >/dev/null 2>&1"; then
    start "missing golangci-lint fails clearly"
    RC=0
    OUT=$(env -i PATH="/usr/bin:/bin" TMPDIR="$TMP_DIR/tmp" make -C "$REPO" lint 2>&1) || RC=$?
    is "fails" not succeeded
    is "explains golangci-lint is required" printed "golangci-lint is required on PATH"
    is "creates no build/custom-gcl" not test -e "$REPO/build/custom-gcl"
fi

FINISHED=1
if [ "$FAIL" -gt 0 ]; then
    echo "$FAIL assertion(s) failed."
    exit 1
fi
echo "All cases of the lint target passed."
