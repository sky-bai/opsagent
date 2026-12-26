#!/usr/bin/env bash
# Check the three offline examples shared by the v0.1.0 and main CLIs.
set -euo pipefail
cli=${1:?pass the path to a trusted opsagent executable}

if ! command -v jq >/dev/null 2>&1; then
  echo "This check requires jq. Install jq or add it to PATH." >&2
  exit 1
fi

check_case() {
  local name=$1 predicate=$2
  printf 'Checking -case %s\n' "$name"
  if ! "$cli" -case "$name" -json | jq -se "length == 1 and (.[0] | ($predicate))" >/dev/null; then
    printf 'Unexpected report. Inspect %s -case %s -json\n' "$cli" "$name" >&2
    exit 1
  fi
}

check_case slow '
  (.evidence | map(.tool)) == ["api","host","logs","db","sql"] and
  .evidence[0].values.previous_p95_ms == 120 and
  .evidence[0].values.p95_ms == 3200 and
  .findings[0].sources == ["db","sql"]'

check_case missing '
  .missing == ["logs","db","sql"] and
  ([.evidence[] | select(.missing == true) | .tool] == .missing) and
  (.findings | length) == 0'

check_case quiet '
  (.evidence | map(.tool)) == ["api"] and
  .evidence[0].values.p95_ms == 145 and
  (.evidence[0].signals | length) == 0 and
  (.missing | length) == 0 and (.findings | length) == 0'

echo "All three offline examples passed."
