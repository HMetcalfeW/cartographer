#!/usr/bin/env bash
# Integration test: validates cartographer --cluster mode against a running kind cluster.
# Prerequisites: run `make integration-cluster-up` first (or `make integration-test` for all-in-one).
# Usage: ./tests/integration/cluster_test.sh
# It reads only the kubeconfig that `make integration-cluster-up` writes under the build
# folder, never the developer's. INTEGRATION_CONTEXT names the context of that file to
# read. The default is the context of the Makefile's kind cluster.

set -euo pipefail

CONTEXT="${INTEGRATION_CONTEXT:-kind-cartographer-integration}"
NAMESPACE="cartographer-test"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
BINARY="$ROOT_DIR/build/integration-test/cartographer"
export KUBECONFIG="$ROOT_DIR/build/integration-test/kubeconfig"
REFS="$SCRIPT_DIR/refs.yaml"
PASS=0
FAIL=0

# ---------- helpers ----------

red()   { printf '\033[1;31m%s\033[0m\n' "$*"; }
green() { printf '\033[1;32m%s\033[0m\n' "$*"; }
bold()  { printf '\033[1m%s\033[0m\n' "$*"; }

assert_contains() {
    local label="$1" haystack="$2" needle="$3"
    if grep -qF -- "$needle" <<<"$haystack"; then
        green "  PASS: $label"
        PASS=$((PASS + 1))
    else
        red "  FAIL: $label — expected to find '$needle'"
        FAIL=$((FAIL + 1))
    fi
}

assert_not_contains() {
    local label="$1" haystack="$2" needle="$3"
    if grep -qF -- "$needle" <<<"$haystack"; then
        red "  FAIL: $label — did NOT expect to find '$needle'"
        FAIL=$((FAIL + 1))
    else
        green "  PASS: $label"
        PASS=$((PASS + 1))
    fi
}

assert_opening() {
    local label="$1" output="$2" opening="$3"
    if [[ "$output" == "$opening"* ]]; then
        green "  PASS: $label"
        PASS=$((PASS + 1))
    else
        red "  FAIL: $label — expected the output to open with '$opening'"
        FAIL=$((FAIL + 1))
    fi
}

assert_file_contains() {
    local label="$1" file="$2" needle="$3"
    if grep -qF -- "$needle" "$file"; then
        green "  PASS: $label"
        PASS=$((PASS + 1))
    else
        red "  FAIL: $label — expected to find '$needle'"
        FAIL=$((FAIL + 1))
    fi
}

# ---------- preflight ----------

bold "=== Cartographer Integration Test ==="
echo ""

if [ ! -x "$BINARY" ] || [ ! -f "$KUBECONFIG" ]; then
    red "Binary or kubeconfig not found in $ROOT_DIR/build/integration-test"
    red "Run 'make integration-cluster-up' first."
    exit 1
fi

# The XXXXXX has to end the template: BSD mktemp leaves it as written before a suffix.
TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/cartographer-integration-XXXXXX")
# bash 3.2 exits 0 after an unbound variable when an EXIT trap is set.
FINISHED=0
cleanup() {
    local rc=$?
    rm -rf "$TMP_DIR"
    [ "$FINISHED$rc" != 00 ] || rc=1
    exit "$rc"
}
trap cleanup EXIT
# cluster.kubeconfig of a .cartographer.yaml in the home folder would win over KUBECONFIG.
export HOME="$TMP_DIR"

# ---------- test 1: namespace-scoped JSON ----------

bold "1. Test: --cluster --namespace $NAMESPACE -o json"

JSON_OUT=$("$BINARY" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o json)

assert_contains "JSON is valid"             "$JSON_OUT" '"nodes"'
assert_contains "JSON schema version"       "$JSON_OUT" '"schemaVersion": 1'
assert_contains "JSON node kind"            "$JSON_OUT" '"kind": "Deployment"'
assert_contains "JSON node name"            "$JSON_OUT" '"name": "web-svc"'
assert_contains "JSON node category"        "$JSON_OUT" '"category": "workloads"'
assert_contains "JSON edge optional"        "$JSON_OUT" '"optional": false'
assert_not_contains "JSON has no group key" "$JSON_OUT" '"group":'
assert_contains "Deployment/web present"    "$JSON_OUT" "$NAMESPACE/Deployment/web"
assert_contains "Service/web-svc present"   "$JSON_OUT" "$NAMESPACE/Service/web-svc"
assert_contains "Secret/db-creds present"   "$JSON_OUT" "$NAMESPACE/Secret/db-creds"
assert_contains "ConfigMap/app-config"      "$JSON_OUT" "$NAMESPACE/ConfigMap/app-config"
assert_contains "ServiceAccount/app-sa"     "$JSON_OUT" "$NAMESPACE/ServiceAccount/app-sa"
assert_contains "RoleBinding/app-binding"   "$JSON_OUT" "$NAMESPACE/RoleBinding/app-binding"
assert_contains "Role/app-role"             "$JSON_OUT" "$NAMESPACE/Role/app-role"
assert_contains "HPA/web-hpa"              "$JSON_OUT" "$NAMESPACE/HorizontalPodAutoscaler/web-hpa"

# Verify cluster-scoped resources do NOT leak into namespace-scoped queries.
assert_not_contains "no ClusterRoles in ns mode"        "$JSON_OUT" 'ClusterRole/'
assert_not_contains "no ClusterRoleBindings in ns mode" "$JSON_OUT" 'ClusterRoleBinding/'

echo ""

# ---------- test 2: DOT output ----------

bold "2. Test: --cluster --namespace $NAMESPACE -o dot"

DOT_OUT=$("$BINARY" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o dot)

assert_opening  "DOT opening"      "$DOT_OUT" "digraph"
assert_contains "DOT Deployment"   "$DOT_OUT" "Deployment/web"

echo ""

# ---------- test 3: Mermaid output ----------

bold "3. Test: --cluster --namespace $NAMESPACE -o mermaid"

MERMAID_OUT=$("$BINARY" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o mermaid)

assert_opening  "Mermaid opening"    "$MERMAID_OUT" "flowchart"
assert_contains "Mermaid ConfigMap"  "$MERMAID_OUT" "app-config"

echo ""

# ---------- test 4: all-namespaces ----------

bold "4. Test: --cluster -A -o json"

# Write to a temp file — all-namespaces output can be hundreds of KB
# (every system ClusterRole/Binding), which exceeds shell variable limits
# on some CI runners.
ALL_NS_FILE="$TMP_DIR/all-namespaces.json"
"$BINARY" analyze --cluster --context "$CONTEXT" -A -o json > "$ALL_NS_FILE"

assert_file_contains "All-ns has nodes"      "$ALL_NS_FILE" '"nodes"'
assert_file_contains "All-ns has the version" "$ALL_NS_FILE" '"schemaVersion": 1'
assert_file_contains "All-ns has our deploy" "$ALL_NS_FILE" "$NAMESPACE/Deployment/web"
assert_file_contains "All-ns has ClusterRoles"        "$ALL_NS_FILE" 'ClusterRole/'
assert_file_contains "All-ns has ClusterRoleBindings" "$ALL_NS_FILE" 'ClusterRoleBinding/'

echo ""

# ---------- test 5: config-driven filtering ----------

bold "5. Test: config-driven exclusion (exclude Service kind)"

FILTER_CONFIG="$TMP_DIR/exclude-kind.yaml"
cat > "$FILTER_CONFIG" <<'EOF'
exclude:
  kinds:
    - Service
EOF

FILTERED_OUT=$("$BINARY" --config "$FILTER_CONFIG" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o json)

assert_not_contains "Service excluded by kind" "$FILTERED_OUT" "$NAMESPACE/Service/web-svc"
assert_contains "Deployment still present"     "$FILTERED_OUT" "$NAMESPACE/Deployment/web"

echo ""

# ---------- test 6: name exclusion ----------

bold "6. Test: config-driven exclusion (exclude web-svc by name)"

NAME_CONFIG="$TMP_DIR/exclude-name.yaml"
cat > "$NAME_CONFIG" <<'EOF'
exclude:
  names:
    - web-svc
EOF

NAME_OUT=$("$BINARY" --config "$NAME_CONFIG" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o json)

assert_not_contains "web-svc excluded by name" "$NAME_OUT" "$NAMESPACE/Service/web-svc"
assert_contains "Deployment still present"      "$NAME_OUT" "$NAMESPACE/Deployment/web"

echo ""

# ---------- test 7: custom kinds that a refs file names ----------

bold "7. Test: --cluster --refs reads custom kinds"

assert_not_contains "no custom kinds in JSON without --refs"    "$JSON_OUT" 'Widget'
assert_not_contains "no custom kinds in DOT without --refs"     "$DOT_OUT" 'Widget'
assert_not_contains "no custom kinds in Mermaid without --refs" "$MERMAID_OUT" 'Widget'
PLAIN_ALL_NS=$("$BINARY" analyze --cluster --context "$CONTEXT" -A -o json | { grep -F 'Widget' || true; })
assert_not_contains "no custom kinds with -A without --refs"    "$PLAIN_ALL_NS" 'Widget'

ERR_FILE="$TMP_DIR/stderr"

REFS_OUT=$("$BINARY" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" --refs "$REFS" -o json 2>"$ERR_FILE") ||
    { cat "$ERR_FILE" >&2; exit 1; }
REFS_ERR=$(cat "$ERR_FILE")

assert_contains "Widget/gear present"          "$REFS_OUT" "\"$NAMESPACE/Widget.example.com/gear\""
assert_contains "WidgetClass has no namespace" "$REFS_OUT" '"WidgetClass.example.com/standard"'
assert_not_contains "no namespaced WidgetClass" "$REFS_OUT" "$NAMESPACE/WidgetClass"
assert_contains "Widget names its class"       "$REFS_OUT" '"reason": "className"'
assert_contains "Widget names its Secret"      "$REFS_OUT" '"reason": "secretName"'

# Other findings of the whole cluster are expected, so only the Widget ones are asserted.
CHECK_RC=0
CHECK_OUT=$("$BINARY" check --cluster --context "$CONTEXT" -A --refs "$REFS" 2>"$ERR_FILE") || CHECK_RC=$?
CHECK_ERR=$(cat "$ERR_FILE")
FAILED_BEFORE=$FAIL

if [ "$CHECK_RC" -eq 1 ]; then
    green "  PASS: check exits 1"
    PASS=$((PASS + 1))
else
    red "  FAIL: check exits 1 — got exit $CHECK_RC"
    FAIL=$((FAIL + 1))
fi
assert_contains "check finds the missing WidgetClass" "$CHECK_OUT" \
    "$NAMESPACE/Widget.example.com/loose -> WidgetClass.example.com/missing (className): not in input"
assert_not_contains "check does not report the existing class" "$CHECK_OUT" 'WidgetClass.example.com/standard'
[ "$FAIL" -eq "$FAILED_BEFORE" ] || printf '%s\n' "$CHECK_ERR" >&2

assert_not_contains "analyze looked the kinds up" "$REFS_ERR" 'discovery:'
assert_not_contains "check looked the kinds up"   "$CHECK_ERR" 'discovery:'

echo ""

# ---------- summary ----------

FINISHED=1
bold "=== Results ==="
green "Passed: $PASS"
if [ "$FAIL" -gt 0 ]; then
    red "Failed: $FAIL"
    exit 1
else
    green "All integration tests passed!"
fi
