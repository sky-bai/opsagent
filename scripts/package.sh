#!/usr/bin/env bash
# Run from the repository root on a Linux amd64 runner with Go, GNU tar and jq.
set -euo pipefail
export LC_ALL=C GOWORK=off CGO_ENABLED=0

number='(0|[1-9][0-9]*)'
if [[ $# != 2 || ! ${1:-} =~ ^v$number\.$number\.$number$ || -z ${2:-} ]]; then
  echo "Usage: bash scripts/package.sh vX.Y.Z EMPTY_OUTPUT_DIR" >&2
  exit 2
fi
version=$1
mkdir -p -- "$2"
out=$(cd -- "$2" && pwd -P)
if [[ -n $(find "$out" -mindepth 1 -maxdepth 1 -print -quit) ]]; then
  echo "Output directory must be empty" >&2
  exit 2
fi

repo=$PWD
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
stage=$work/stage
mkdir -p "$stage/examples/cri" "$stage/examples/outcomes" "$stage/examples/sources" "$stage/configs" "$work/dist" "$stage/examples/incident" "$stage/examples/nginx"
cp examples/incident/{app.jsonl,db.json,host.json,README.md} "$stage/examples/incident/"
cp examples/cri/{requests.cri,README.md} "$stage/examples/cri/"
cp examples/outcomes/{orders.jsonl,orders-map.json,labels.jsonl,labels-map.json,README.md} "$stage/examples/outcomes/"
cp examples/sources/{mysql.json,redis.json,rabbitmq.json,README.md} "$stage/examples/sources/"
cp examples/nginx/{timed.jsonl,timed.txt} "$stage/examples/nginx/"
cp LICENSE THIRD_PARTY_NOTICES.md "$stage/"
cp configs/collect.example.yaml "$stage/configs/"
goroot=$(go env GOROOT)
cp "$goroot/LICENSE" "$stage/GO-LICENSE"
cp "$goroot/PATENTS" "$stage/GO-PATENTS"

for os in linux darwin; do
  for arch in amd64 arm64; do
    archive="opsagent_${version}_${os}_${arch}.tar.gz"
    echo "Building $archive"
    GOOS=$os GOARCH=$arch go build -mod=readonly -trimpath -buildvcs=false \
      -ldflags='-s -w' -o "$stage/opsagent" ./cmd/opsagent
    tar --mtime=@0 --owner=0 --group=0 --numeric-owner -czf "$work/dist/$archive" \
      -C "$stage" opsagent LICENSE THIRD_PARTY_NOTICES.md GO-LICENSE GO-PATENTS configs/collect.example.yaml examples/
  done
done

(
  cd "$work/dist"
  sha256sum -- *.tar.gz > SHA256SUMS
  sha256sum --check --strict SHA256SUMS
  mkdir "$work/check"
  tar -xzf "opsagent_${version}_linux_amd64.tar.gz" -C "$work/check"
  cd "$work/check"
  # Check the shipped binary and YAML together, outside the source tree.
  bash "$repo/scripts/check-replay.sh" ./opsagent
  ./opsagent -case slow -json |
    jq -se 'length == 1 and (.[0] |
      .service == "orders-api" and
      [.evidence[].tool] == ["api","host","logs","db","sql"] and
      .findings[0].sources == ["db","sql"])'
)
mv "$work/dist"/* "$out/"
