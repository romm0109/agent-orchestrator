#!/bin/bash
# Builds the folder that installs PullCrew on a Linux server with no internet.
# It needs the "pullcrew" image (docs/openshift.md), Go, zstd and the internet:
#   bash deploy/vm/build.sh <version> <folder>
set -euo pipefail

version="$1"
mkdir -p "$2"
out="$(cd "$2" && pwd)/PullCrew-$version-vm-x64"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# The agents that work in containers, and images that projects' services often use.
agents=(${VM_AGENTS:-opencode-v2=2.7.0})
services=(${VM_SERVICES:-postgres:17-alpine redis:7-alpine})

mkdir "$out" "$out/docker" "$out/images"
docker build -t pullcrew-vm -f "$here/Dockerfile" "$here"
bases=$(cd "$here/../../backend" && go run ./cmd/vm-images "${agents[@]}" | sort -u)
for image in "${services[@]}"; do
	docker image inspect "$image" >/dev/null 2>&1 || docker pull -q "$image"
done
# shellcheck disable=SC2086
docker save pullcrew-vm $bases "${services[@]}" | zstd -T0 -q -o "$out/images.tar.zst"

engine=$(docker create docker:29-dind)
trap 'docker rm "$engine" >/dev/null' EXIT
for program in docker dockerd docker-init docker-proxy runc containerd-shim-runc-v2 ctr containerd; do
	docker cp -q "$engine:/usr/local/bin/$program" "$out/docker/" 2>/dev/null || [ "$program" = containerd ]
done

cp "$here/install.sh" "$here/pullcrew" "$here/settings.env" "$out/"
echo 'Put more images here, each a file from "docker save", and install.sh loads them too.' > "$out/images/README.txt"
(cd "$out" && find . -type f ! -name SHA256SUMS ! -path './images/*' ! -name settings.env | sort | xargs sha256sum > SHA256SUMS)
du -sh "$out"
