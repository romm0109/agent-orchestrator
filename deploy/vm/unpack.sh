#!/bin/bash
# PullCrew for a Linux server with no internet, in one file:
#   sudo bash PullCrew-linux.run
set -euo pipefail
[ "$(id -u)" = 0 ] || exec sudo bash "$0" "$@"
folder=$(mktemp -d /var/tmp/pullcrew.XXXXXX)
trap 'rm -r "$folder"' EXIT
echo "Unpacking PullCrew"
tail -n +16 "$0" | tar -x --no-same-owner -C "$folder" || {
	echo "Stopped: this file could not be unpacked. Copy or download it again, and check that /var/tmp has 3 GB free." >&2
	exit 1
}
bash "$folder/install.sh" "$@"
exit
# The files follow as a tar archive.
