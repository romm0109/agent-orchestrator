#!/bin/bash
# Starts PullCrew in a pod as whatever user OpenShift picks.
set -euo pipefail
umask 0007

# An empty setting means the tool's own default.
for name in NPM_CONFIG_REGISTRY PIP_INDEX_URL LITELLM_MODEL; do
	[ -n "${!name:-}" ] || unset "$name"
done

mkdir -p "$HOME" "$PULLCREW_RUN_DIR"

if ! whoami >/dev/null 2>&1; then
	echo "pullcrew:x:$(id -u):0:PullCrew:$HOME:/bin/bash" >> /etc/passwd
fi
USER=$(whoami)
export USER LOGNAME="$USER"

environment=$(node --no-warnings /opt/pullcrew/configure.mjs)
eval "$environment"

if [ "$#" -gt 0 ]; then
	exec "$@"
fi

# After a crash the leftover file names a process number that this start uses again.
rm -f "${AO_RUN_FILE:-$HOME/.ao/running.json}"
/opt/pullcrew/open-remote.sh &
exec ao serve --foreground
