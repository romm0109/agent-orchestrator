#!/bin/bash
# Builds the one file that installs PullCrew on a Linux server with no internet.
# It needs the "pullcrew" image (docs/openshift.md), Go, zstd and the internet:
#   bash deploy/vm/build.sh <folder>
set -euo pipefail

mkdir -p "$1"
file="$(cd "$1" && pwd)/PullCrew-linux.run"
out=$(mktemp -d)
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# The agents that work in containers, and images that projects' services often use.
agents=(${VM_AGENTS:-opencode-v2=2.7.0})
services=(${VM_SERVICES:-postgres:17-alpine redis:7-alpine})

mkdir "$out/docker" "$out/iptables"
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

docker run --rm --entrypoint sh docker:29-dind -c '
	mkdir /tmp/iptables
	cp -L /usr/sbin/xtables-nft-multi $(ldd /usr/sbin/xtables-nft-multi | grep -o "/[^ ]*\.so[^ ]*") /tmp/iptables/
	cp -r /usr/lib/xtables /tmp/iptables/
	tar -c -C /tmp/iptables .' | tar -x --no-same-owner -C "$out/iptables"
cp "$here/iptables" "$out/iptables/"
cp "$here/install.sh" "$here/pullcrew" "$here/settings.env" "$out/"
(cd "$out" && find . -type f ! -name SHA256SUMS | sort | xargs sha256sum > SHA256SUMS)
{ cat "$here/unpack.sh"; tar -c -C "$out" .; } > "$file"
# GitHub takes files under 2 GiB in a release.
ls -lh "$file"
