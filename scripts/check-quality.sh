#!/usr/bin/env bash
# Run each module even if an earlier check fails. Keep the job red on any error.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GOBIN="$work"
go version

case ${1:-} in
  staticcheck) go install honnef.co/go/tools/cmd/staticcheck@v0.8.2 ;;
  govulncheck) go install golang.org/x/vuln/cmd/govulncheck@v1.11.0 ;;
  coverage) printf '| Go module | Statement coverage |\n| --- | ---: |\n' > "$work/results" ;;
  *) echo "usage: $0 staticcheck|govulncheck|coverage" >&2; exit 2 ;;
esac

check_module() {
  case "$1" in
    staticcheck)
      # Print style diagnostics too, but only block on non-style findings.
      "$work/staticcheck" -fail='all,-ST*' ./... ;;
    govulncheck)
      "$work/govulncheck" -show verbose ./... ;;
    coverage)
      go test -count=1 -mod=readonly -coverprofile="$work/profile" ./... || return 1
      local total
      total=$(go tool cover -func="$work/profile" | awk '$1 == "total:" {print $NF}') || return 1
      [[ $total =~ ^[0-9]+([.][0-9]+)?%$ ]] || return 1
      printf '| %s | %s |\n' "$2" "$total" >> "$work/results" ;;
  esac
}

status=0
for module in . examples/sdk-client examples/mcp-stdio; do
  printf '\n== %s in %s ==\n' "$1" "$module"
  if ! (cd "$module" && check_module "$1" "$module"); then
    echo "Failed: $1 in $module" >&2
    status=1
    if [[ $1 == coverage ]]; then
      printf '| %s | failed |\n' "$module" >> "$work/results"
    fi
  fi
done

if [[ $1 == coverage ]]; then
  cat "$work/results"
  if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
    cat "$work/results" >> "$GITHUB_STEP_SUMMARY"
  fi
fi
exit "$status"
