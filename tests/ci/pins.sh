#!/usr/bin/env bash
# Checks that ci.yml and release.yml pin the same GoReleaser and build images, so
# that what CI tries is what a release runs.
# Usage: ./tests/ci/pins.sh

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."
FILES=(.github/workflows/ci.yml .github/workflows/release.yml)
FAILED=0

# values FILE ACTION KEY prints a line for each step of FILE that uses ACTION: the
# value of KEY, or "(none)". KEY is "uses", a key of the step, or else a key of the
# step's "with". A value in a block scalar counts as none, because its first line
# says nothing about the pin. A line that names ACTION in any case, and is not read
# as a plain `uses: ACTION@` of a step, prints as "(unread)": GitHub can run such a
# step, so skipping the line would hide the step's pins.
values() {
    awk -v action="$2" -v key="$3" '
        function end_step() {
            if (uses) print (value == "" || value ~ /^[|>]/) ? "(none)" : value
            uses = 0
            value = ""
        }
        # The keys from the top of the file down to the last line read, with "-" for a
        # list item. A line is under the nearest line above it that is less indented,
        # and a list may be at the indent of its key.
        function path(    i, p) {
            for (i = 1; i <= n; i++) p = p "/" name[i]
            return p
        }
        BEGIN {
            step = "^/jobs/[^/]+/steps/-"
            wanted = step (key == "uses" ? "/" : "/with/") key "$"
        }
        /^[[:space:]]*(#|$)/ { next }
        {
            col = match($0, /[^ ]/) - 1
            line = substr($0, col + 1)
            if (match(line, /^-( +|$)/)) {
                while (n && (at[n] > col || (at[n] == col && name[n] == "-"))) n--
                at[++n] = col
                name[n] = "-"
                if (path() ~ (step "$")) end_step()
                col += RLENGTH
                line = substr(line, RLENGTH + 1)
            }
            while (n && at[n] >= col) n--
            if (match(line, /:( |$)/)) {
                at[++n] = col
                name[n] = substr(line, 1, RSTART - 1)
            }
            read = path() ~ (step "/uses$") && index(line, "uses: " action "@") == 1
            if (read) uses = 1
            code = $0
            sub(/[[:space:]]+#.*$/, "", code)
            if (!read && index(tolower(code), tolower(action))) print "(unread) " FNR ": " line
            if (path() ~ wanted && index(line, key ": ") == 1) {
                value = substr(line, length(key) + 3)
                # The comment after an action names its version, which is part of the pin.
                if (key != "uses") sub(/[[:space:]]+#.*$/, "", value)
            }
        }
        END { end_step() }
    ' "$1"
}

# check PIN ACTION KEY: every step of both files that uses ACTION has one value of
# KEY, and each file has such a step.
check() {
    local file found value all="" report=""
    for file in "${FILES[@]}"; do
        found=$(values "$file" "$2" "$3")
        if grep -q '^(unread) ' <<<"$found"; then
            printf 'pins: %s: cannot read a line of %s that names %s\n' "$1" "$file" "$2" >&2
            sed -n 's/^(unread) /  line /p' <<<"$found" >&2
            FAILED=1
            return
        fi
        if [ -z "$found" ] || grep -qxF '(none)' <<<"$found"; then
            printf 'pins: %s: not found in %s\n' "$1" "$file" >&2
            FAILED=1
            return
        fi
        while IFS= read -r value; do
            all+="$value"$'\n'
            report+="  $file: $value"$'\n'
        done <<<"$found"
    done
    if [[ $(printf '%s' "$all" | sort -u) == *$'\n'* ]]; then
        printf 'pins: %s: the values differ\n%s' "$1" "$report" >&2
        FAILED=1
    fi
}

check "GoReleaser version" goreleaser/goreleaser-action version
check "GoReleaser action" goreleaser/goreleaser-action uses
check "binfmt image" docker/setup-qemu-action image
check "buildkit image" docker/setup-buildx-action driver-opts

[ "$FAILED" -eq 0 ] || exit 1
echo "The pins of ci.yml and release.yml are equal."
