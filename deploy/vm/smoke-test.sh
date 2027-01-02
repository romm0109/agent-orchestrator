#!/bin/bash
# Installs a package on this machine and checks that it works. Only for a throwaway machine:
#   sudo bash deploy/vm/smoke-test.sh <PullCrew-linux.run>
set -euo pipefail

mkdir -p /etc/pullcrew
sed -e 's|^GITLAB_HOST=.*|GITLAB_HOST=gitlab.invalid|' -e 's|^GITLAB_TOKEN=.*|GITLAB_TOKEN=test|' \
	-e 's|^LITELLM_BASE_URL=.*|LITELLM_BASE_URL=https://litellm.invalid|' -e 's|^LITELLM_API_KEY=.*|LITELLM_API_KEY=test|' \
	-e 's|^GIT_USER_NAME=.*|GIT_USER_NAME=Test|' -e 's|^GIT_USER_EMAIL=.*|GIT_USER_EMAIL=test@example.com|' \
	"$(dirname "$0")/settings.env" > /etc/pullcrew/settings.env

bash "$1"
for _ in $(seq 60); do
	agents=$(docker exec pullcrew ao docker agents ls)
	grep -Eq '^opencode-v2 +ready ' <<<"$agents" && break
	sleep 3
done
echo "$agents"
grep -Eq '^opencode-v2 +ready ' <<<"$agents" || { docker logs --tail 60 pullcrew >&2; exit 1; }

base=$(docker image ls --format '{{.Repository}}:{{.Tag}}' | grep -m1 '^ao-base-opencode-v2:')
docker run --rm --network none --entrypoint sh "$base" -c 'command -v chromium && command -v agent-browser && command -v git && command -v glab'

docker exec pullcrew sh -ec '
	git init -qb main "$HOME/limits" && git -C "$HOME/limits" commit -q --allow-empty -m first
	ao project add --path "$HOME/limits" --id limits --worker-agent opencode-v2 --orchestrator-agent opencode-v2 --default-branch main
	ao project set-config limits --docker-memory 1
	echo "{\"version\":1,\"test\":[\"tail /dev/zero\"]}" > /tmp/limits.json'
echo "Memory limit, with cgroup v$(docker info --format '{{.CgroupVersion}}'):"
tried=$(docker exec pullcrew ao docker setup try /tmp/limits.json --project limits 2>&1) && { echo "A try-out passed its memory limit: $tried" >&2; exit 1; }
echo "$tried"
grep -q 'its container reached its memory limit' <<<"$tried"
bash "$1"
docker exec pullcrew sh -c 'mkdir -p "$HOME/.ao/data/chat-hosts/old" && echo 7 > "$HOME/.ao/data/chat-hosts/old/host.lock"'
docker kill pullcrew >/dev/null
docker start pullcrew >/dev/null
for _ in $(seq 60); do
	curl -fs http://127.0.0.1:3011/api/v1/identity >/dev/null && break
	sleep 2
done
curl -fsS http://127.0.0.1:3011/api/v1/identity >/dev/null || { docker logs --tail 20 pullcrew >&2; exit 1; }
! docker exec pullcrew sh -c 'test -e "$HOME/.ao/data/chat-hosts/old/host.lock"' || { echo "A restart kept the process record of an old chat." >&2; exit 1; }
[ "$(docker ps --filter 'name=^pullcrew$' --format x)" = x ]
echo "The package installs, updates, comes back after a crash, limits memory, and its agent works in a container."
