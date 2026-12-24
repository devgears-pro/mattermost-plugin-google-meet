#!/usr/bin/env bash
set -euo pipefail

profile="${1:?usage: check-coverage.sh <coverage profile> [minimum percent]}"
minimum="${2:-85}"
go_bin="${GO:-go}"

total="$("$go_bin" tool cover -func="$profile" | awk '/^total:/ {gsub("%", "", $3); print $3}')"
if [[ -z "$total" ]]; then
    echo "Could not read total coverage from $profile" >&2
    exit 1
fi

printf 'Go statement coverage: %s%% (minimum %s%%)\n' "$total" "$minimum"
if ! awk -v total="$total" -v minimum="$minimum" 'BEGIN { exit !(total + 0 >= minimum + 0) }'; then
    echo "Go coverage $total% is below the required $minimum%" >&2
    exit 1
fi
