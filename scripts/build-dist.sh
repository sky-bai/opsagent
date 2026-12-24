#!/usr/bin/env bash
# Build and exercise the same deliverables in pull requests and tag builds.
set -euo pipefail
version=${1:?expected vX.Y.Z}
out=${2:?expected empty output directory}
revision=$(git rev-parse HEAD)
image="ghcr.io/sky-bai/opsagent:$version"

bash scripts/package.sh "$version" "$out"
docker build --platform linux/amd64 --provenance=false --build-arg VERSION="$version" --build-arg REVISION="$revision" -t "$image" .
bash scripts/check-container.sh "$image" "$version" "$revision"

# Also support an offline install without a registry account.
archive="opsagent_${version}_docker_linux_amd64.tar.gz"
docker save "$image" | gzip -n > "$out/$archive"
(
  cd "$out"
  sha256sum "$archive" >> SHA256SUMS
  sha256sum --check --strict SHA256SUMS
)
id=$(docker image inspect --format '{{.Id}}' "$image")
docker image rm "$image"
docker load -i "$out/$archive"
test "$(docker image inspect --format '{{.Id}}' "$image")" = "$id"
bash scripts/check-container.sh "$image" "$version" "$revision"
