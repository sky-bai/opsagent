#!/usr/bin/env bash
# Reproduce the comparison entirely offline. Never add to the caller's index.
set -euo pipefail
umask 077

if (( $# < 1 || $# > 2 )) || [[ ! -f "$1" || ! -x "$1" ]]; then
  echo 'Usage: bash replay.sh PATH_TO_OPSAGENT [markdown|text|json]' >&2
  exit 2
fi
binary=$1
[[ $binary = /* ]] || binary="$PWD/$binary"
format=${2:-markdown}
case "$format" in
  markdown|text|json) ;;
  *) echo 'Choose markdown, text or json.' >&2; exit 2 ;;
esac

work=$(mktemp -d /tmp/opsagent-changes.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
repo="$work/orders"
mkdir "$repo" "$work/home" "$work/template"

demo_git() {
  env -i PATH="$PATH" HOME="$work/home" LC_ALL=C GIT_CONFIG_NOSYSTEM=1 \
    GIT_CONFIG_GLOBAL=/dev/null GIT_ALLOW_PROTOCOL= GIT_TERMINAL_PROMPT=0 \
    GIT_AUTHOR_NAME=Demo GIT_AUTHOR_EMAIL=demo@example.org \
    GIT_COMMITTER_NAME=Demo GIT_COMMITTER_EMAIL=demo@example.org \
    GIT_AUTHOR_DATE=2026-01-01T00:00:00Z GIT_COMMITTER_DATE=2026-01-01T00:00:00Z \
    git -C "$repo" -c core.hooksPath=/dev/null "$@"
}

demo_git init --quiet --template="$work/template"
cat >"$repo/submit.go" <<'GO'
package orders

func Submit(quantity int) bool {
	return Validate(quantity)
}
GO
cat >"$repo/validate.go" <<'GO'
package orders

func Validate(quantity int) bool {
	return quantity >= 1
}
GO
demo_git add -- submit.go validate.go
demo_git commit --quiet -m 'Accept positive order quantities'
base=$(demo_git rev-parse HEAD)
cat >"$repo/validate.go" <<'GO'
package orders

func Validate(quantity int) bool {
	return quantity > 1
}
GO
demo_git add -- validate.go
demo_git commit --quiet -m 'Change the minimum order quantity'
head=$(demo_git rev-parse HEAD)

cat >"$work/windows.json" <<'JSON'
{
  "schema": 1,
  "start": "2026-01-01T00:00:00Z",
  "minutes": 5,
  "services": [{
    "service": "orders", "source": "app",
    "windows": [
      {"lines": 100, "labeled": 100, "errors": 0},
      {"lines": 100, "labeled": 100, "errors": 22}
    ]
  }]
}
JSON
digest=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
cat >"$work/deployments.json" <<JSON
{
  "schema": 1, "start": "2026-01-01T00:05:00Z", "end": "2026-01-01T00:10:00Z",
  "deployments": [{"service":"orders","digest":"$digest"}],
  "builds": [{"digest":"$digest","revision":"$head"}]
}
JSON
cat >"$work/frames.json" <<JSON
{
  "schema": 1, "start": "2026-01-01T00:05:00Z", "end": "2026-01-01T00:10:00Z",
  "frames": [{"service":"orders","file":"submit.go","line":4,"revision":"$head"}]
}
JSON
cat >"$work/changes.json" <<JSON
{
  "schema": 1, "start": "2026-01-01T00:05:00Z", "end": "2026-01-01T00:10:00Z",
  "rollouts": [{"service":"orders","source":"app","base":"$base","deployed_at":"2026-01-01T00:05:00Z"}]
}
JSON

env -i PATH="$PATH" HOME="$work/home" LC_ALL=C "$binary" fleet \
  --file "$work/windows.json" --repo "$repo" --deployments "$work/deployments.json" \
  --frames "$work/frames.json" --changes "$work/changes.json" --format "$format"
