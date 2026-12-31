#!/bin/bash
# Starts an image the way OpenShift's restricted profile does, with no network:
#   bash deploy/openshift/smoke-test.sh <image>
set -euo pipefail

image="$1"
pod=$(docker run -d --network none --user 1000650000:0 --cap-drop ALL --security-opt no-new-privileges -e AO_TLS_SKIP_VERIFY=true "$image")
trap 'docker rm -f "$pod" >/dev/null' EXIT

in_pod() { docker exec "$pod" "$@"; }

for _ in $(seq 60); do
	in_pod curl -fs http://127.0.0.1:3011/api/v1/identity >/dev/null 2>&1 && break
	sleep 2
done
in_pod curl -fs http://127.0.0.1:3011/api/v1/identity || { docker logs "$pod" >&2; exit 1; }
echo
in_pod ao remote pair >/dev/null

agents=$(in_pod ao agent ls)
for agent in opencode-v2 claude-code codex qwen kilocode crush pi; do
	grep -Eq "^$agent +.* installed " <<<"$agents" || { echo "$agent is not installed in the image" >&2; exit 1; }
done
for tool in node npm python3 pip3 git git-lfs ssh gh glab rg jq curl ps lsof unzip agent-browser; do
	in_pod sh -c "command -v $tool" >/dev/null || { echo "$tool is not in the image" >&2; exit 1; }
done
page=$(in_pod chromium --headless --dump-dom 'data:text/html;charset=utf-8,<p>שלום</p>' 2>/dev/null)
grep -q 'שלום' <<<"$page" || { echo "Chromium cannot show a page" >&2; exit 1; }
docker kill "$pod" >/dev/null
docker start "$pod" >/dev/null
for _ in $(seq 60); do
	in_pod ao remote pair >/dev/null 2>&1 && break
	sleep 2
done
in_pod ao remote pair >/dev/null || { echo "PullCrew does not start again after it was killed" >&2; exit 1; }
echo "The image starts with no network as a random user."
