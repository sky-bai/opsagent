#!/usr/bin/env bash
# Run on a Linux Docker host with jq. The image must already be local.
set -euo pipefail
if [[ $# != 1 && $# != 3 ]]; then
  echo 'Usage: bash scripts/check-container.sh IMAGE [VERSION REVISION]' >&2
  exit 2
fi
image=$1
flags=(--pull=never --read-only --network=none --cap-drop=ALL --security-opt=no-new-privileges=true)

echo "Checking entrypoint, identity and image metadata"
docker image inspect "$image" |
  jq -e --arg version "${2:-}" --arg revision "${3:-}" '
    .[0] | {os: .Os, arch: .Architecture, bytes: .Size, user: .Config.User,
            version: .Config.Labels["org.opencontainers.image.version"],
            revision: .Config.Labels["org.opencontainers.image.revision"]},
      (.Os == "linux" and .Architecture == "amd64" and (.Config | (
        .Entrypoint == ["/opsagent"] and .User == "65532:65532" and
        .Labels["org.opencontainers.image.source"] == "https://github.com/sky-bai/opsagent" and
        .Labels["org.opencontainers.image.licenses"] == "Apache-2.0" and
        ($version == "" or .Labels["org.opencontainers.image.version"] == $version) and
        ($revision == "" or .Labels["org.opencontainers.image.revision"] == $revision)
      )))'

echo "Checking offline diagnosis in a read-only container"
docker run --rm "${flags[@]}" "$image" -case slow -json |
  jq -se 'length == 1 and (.[0] |
    .service == "orders-api" and .planner == "离线规则" and
    [.evidence[].tool] == ["api", "host", "logs", "db", "sql"] and
    .findings[0].sources == ["db", "sql"])'

echo "Checking loopback startup and SIGTERM handling"
cid=$(docker run -d "${flags[@]}" "$image" -serve -port 0)
trap 'docker rm -f "$cid" >/dev/null || true' EXIT
for _ in {1..40}; do
  if docker logs "$cid" | grep -Eq '^OpsAgent http://127\.0\.0\.1:[1-9][0-9]*$'; then
    docker logs "$cid"
    docker stop --signal SIGTERM --time 15 "$cid" >/dev/null
    code=$(docker wait "$cid")
    echo "Exit code after SIGTERM: $code"
    test "$code" = 0
    exit 0
  fi
  sleep 0.25
done
docker logs "$cid" >&2
echo "Loopback startup message missing" >&2
exit 1
