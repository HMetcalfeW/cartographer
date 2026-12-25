#!/usr/bin/env bash
# Integration test: validates cartographer --cluster mode against a running kind cluster.
# Prerequisites: run `make integration-cluster-up` first (or `make integration-test` for all-in-one).
# Usage: ./tests/integration/cluster_test.sh
# INTEGRATION_CONTEXT names the kubeconfig context to read. The default is the context
# of the Makefile's kind cluster, so that the current context is never read.

set -euo pipefail

CONTEXT="${INTEGRATION_CONTEXT:-kind-cartographer-integration}"
NAMESPACE="cartographer-test"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
BINARY="$ROOT_DIR/build/integration-test/cartographer"
REFS="$SCRIPT_DIR/refs.yaml"
PASS=0
FAIL=0

# ---------- helpers ----------

red()   { printf '\033[1;31m%s\033[0m\n' "$*"; }
green() { printf '\033[1;32m%s\033[0m\n' "$*"; }
bold()  { printf '\033[1m%s\033[0m\n' "$*"; }

assert_contains() {
    local label="$1" haystack="$2" needle="$3"
    if printf '%s' "$haystack" | grep -qF -- "$needle"; then
        green "  PASS: $label"
        PASS=$((PASS + 1))
    else
        red "  FAIL: $label — expected to find '$needle'"
        FAIL=$((FAIL + 1))
    fi
}

assert_not_contains() {
    local label="$1" haystack="$2" needle="$3"
    if printf '%s' "$haystack" | grep -qF -- "$needle"; then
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

if [ ! -x "$BINARY" ]; then
    red "Binary not found at $BINARY"
    red "Run 'make integration-cluster-up' first."
    exit 1
fi

# ---------- test 1: namespace-scoped JSON ----------

bold "1. Test: --cluster --namespace $NAMESPACE -o json"

JSON_OUT=$("$BINARY" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o json 2>/dev/null)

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

DOT_OUT=$("$BINARY" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o dot 2>/dev/null)

assert_opening  "DOT opening"      "$DOT_OUT" "digraph"
assert_contains "DOT Deployment"   "$DOT_OUT" "Deployment/web"

echo ""

# ---------- test 3: Mermaid output ----------

bold "3. Test: --cluster --namespace $NAMESPACE -o mermaid"

MERMAID_OUT=$("$BINARY" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o mermaid 2>/dev/null)

assert_opening  "Mermaid opening"    "$MERMAID_OUT" "flowchart"
assert_contains "Mermaid ConfigMap"  "$MERMAID_OUT" "app-config"

echo ""

# ---------- test 4: all-namespaces ----------

bold "4. Test: --cluster -A -o json"

# Write to a temp file — all-namespaces output can be hundreds of KB
# (every system ClusterRole/Binding), which exceeds shell variable limits
# on some CI runners.
ALL_NS_FILE=$(mktemp /tmp/cartographer-allns-XXXXXX.json)
"$BINARY" analyze --cluster --context "$CONTEXT" -A -o json > "$ALL_NS_FILE" 2>/dev/null

assert_file_contains "All-ns has nodes"      "$ALL_NS_FILE" '"nodes"'
assert_file_contains "All-ns has the version" "$ALL_NS_FILE" '"schemaVersion": 1'
assert_file_contains "All-ns has our deploy" "$ALL_NS_FILE" "$NAMESPACE/Deployment/web"
assert_file_contains "All-ns has ClusterRoles"        "$ALL_NS_FILE" 'ClusterRole/'
assert_file_contains "All-ns has ClusterRoleBindings" "$ALL_NS_FILE" 'ClusterRoleBinding/'
rm -f "$ALL_NS_FILE"

echo ""

# ---------- test 5: config-driven filtering ----------

bold "5. Test: config-driven exclusion (exclude Service kind)"

FILTER_CONFIG=$(mktemp /tmp/cartographer-test-XXXXXX.yaml)
cat > "$FILTER_CONFIG" <<'EOF'
exclude:
  kinds:
    - Service
EOF

FILTERED_OUT=$("$BINARY" --config "$FILTER_CONFIG" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o json 2>/dev/null)
rm -f "$FILTER_CONFIG"

assert_not_contains "Service excluded by kind" "$FILTERED_OUT" "$NAMESPACE/Service/web-svc"
assert_contains "Deployment still present"     "$FILTERED_OUT" "$NAMESPACE/Deployment/web"

echo ""

# ---------- test 6: name exclusion ----------

bold "6. Test: config-driven exclusion (exclude web-svc by name)"

NAME_CONFIG=$(mktemp /tmp/cartographer-test-XXXXXX.yaml)
cat > "$NAME_CONFIG" <<'EOF'
exclude:
  names:
    - web-svc
EOF

NAME_OUT=$("$BINARY" --config "$NAME_CONFIG" analyze --cluster --context "$CONTEXT" --namespace "$NAMESPACE" -o json 2>/dev/null)
rm -f "$NAME_CONFIG"

assert_not_contains "web-svc excluded by name" "$NAME_OUT" "$NAMESPACE/Service/web-svc"
assert_contains "Deployment still present"      "$NAME_OUT" "$NAMESPACE/Deployment/web"

echo ""

# ---------- test 7: custom kinds that a refs file names ----------

bold "7. Test: --cluster --refs reads custom kinds"

assert_not_contains "no custom kinds in JSON without --refs"    "$JSON_OUT" 'Widget'
assert_not_contains "no custom kinds in DOT without --refs"     "$DOT_OUT" 'Widget'
assert_not_contains "no custom kinds in Mermaid without --refs" "$MERMAID_OUT" 'Widget'
PLAIN_ALL_NS=$("$BINARY" analyze --cluster --context "$CONTEXT" -A -o json 2>/dev/null | { grep -F 'Widget' || true; })
assert_not_contains "no custom kinds with -A without --refs"    "$PLAIN_ALL_NS" 'Widget'

ERR_FILE=$(mktemp /tmp/cartographer-stderr-XXXXXX)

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
rm -f "$ERR_FILE"

assert_contains "check exits 1" "exit $CHECK_RC" "exit 1"
assert_contains "check finds the missing WidgetClass" "$CHECK_OUT" \
    "$NAMESPACE/Widget.example.com/loose -> WidgetClass.example.com/missing (className): not in input"
assert_not_contains "check does not report the existing class" "$CHECK_OUT" 'WidgetClass.example.com/standard'

assert_not_contains "analyze looked the kinds up" "$REFS_ERR" 'discovery:'
assert_not_contains "check looked the kinds up"   "$CHECK_ERR" 'discovery:'

echo ""

# ---------- summary ----------

bold "=== Results ==="
green "Passed: $PASS"
if [ "$FAIL" -gt 0 ]; then
    red "Failed: $FAIL"
    exit 1
else
    green "All integration tests passed!"
fi
