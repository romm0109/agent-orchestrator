#!/bin/bash
# Installs PullCrew on a Linux server with no internet, or updates it:
#   sudo bash install.sh
set -euo pipefail
cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")"

settings=/etc/pullcrew/settings.env
home=/var/lib/pullcrew

step() { printf '\n== %s\n' "$*"; }
fail() { printf '\nStopped: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || exec sudo bash ./install.sh "$@"
# On Red Hat's Linux, sudo does not look in /usr/local/bin.
link=
case ":$PATH:" in
	*:/usr/local/bin:*) ;;
	*) link=1; export PATH="$PATH:/usr/local/bin" ;;
esac
[ "$(uname -s) $(uname -m)" = "Linux x86_64" ] || fail "this package is for Linux on x86_64, and this is $(uname -s) $(uname -m)."
mkdir -p "$home" /etc/pullcrew
free=$(df -Pk "$home" | awk 'NR == 2 { print int($4 / 1048576) }')
[ "$free" -ge 25 ] || fail "$home has $free GB free. PullCrew needs 25 GB, and more for your projects."

step "Checking that the files were copied whole"
sha256sum --quiet -c SHA256SUMS || fail "a file is damaged. Copy the folder to this server again."

install_docker() {
	command -v systemctl >/dev/null || fail "this server has no systemd, which starts Docker. Install Docker yourself and run this again."
	if ! command -v iptables >/dev/null; then
		echo "Docker needs the iptables program, which this server does not have. Installing it."
		if command -v apt-get >/dev/null; then
			apt-get update -q && apt-get install -qy iptables || true
		elif command -v dnf >/dev/null; then
			dnf install -qy iptables-nft || true
		fi
		command -v iptables >/dev/null || fail "iptables could not be installed. Install the iptables package (iptables-nft on Red Hat) and run this again."
	fi
	install -m 0755 docker/* /usr/local/bin/
	getent group docker >/dev/null || groupadd --system docker
	# The network of a virtual machine can carry smaller packets than Docker assumes.
	local mtu
	mtu=$(cat "/sys/class/net/$(awk '$2 == "00000000" { print $1; exit }' /proc/net/route)/mtu" 2>/dev/null) || mtu=1500
	[ "$mtu" -lt 1500 ] || mtu=1500
	sed "s/MTU/$mtu/" > /etc/systemd/system/docker.service <<'UNIT'
[Unit]
Description=Docker
After=network-online.target firewalld.service
Wants=network-online.target

[Service]
Type=notify
ExecStart=/usr/local/bin/dockerd --mtu=MTU
ExecReload=/bin/kill -s HUP $MAINPID
Environment=PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
Restart=always
RestartSec=2
TimeoutStartSec=0
LimitNOFILE=1048576
TasksMax=infinity
Delegate=yes
KillMode=process

[Install]
WantedBy=multi-user.target
UNIT
	systemctl daemon-reload
	systemctl enable --now docker.service || { journalctl -u docker.service -n 30 --no-pager >&2; fail "Docker did not start. Its log is above."; }
}

step "Docker"
if ! command -v docker >/dev/null && ! command -v dockerd >/dev/null; then
	install_docker
elif [ "$(readlink -f "$(command -v dockerd || true)")" = /usr/local/bin/dockerd ] && ! docker info >/dev/null 2>&1; then
	install_docker
fi
version=$(docker info --format '{{.ServerVersion}}' 2>/dev/null) || fail "Docker is installed but does not answer. Start it (sudo systemctl start docker) and run this again."
[ "${version%%.*}" -ge 24 ] 2>/dev/null || fail "this server has Docker $version. PullCrew needs Docker 24 or newer."
echo "Docker $version runs."

step "Loading the images (a few minutes)"
docker load -q -i images.tar.zst
for file in images/*.tar*; do
	[ ! -f "$file" ] || docker load -q -i "$file"
done

value() { sed -n "s/^$1=//p" "$settings" | tail -n 1; }
store() {
	local file
	file=$(mktemp)
	grep -v "^$1=" "$settings" > "$file" || true
	printf '%s=%s\n' "$1" "$2" >> "$file"
	cat "$file" > "$settings"
	rm "$file"
}
ask() {
	local answer
	[ -z "$(value "$1")" ] || return 0
	[ -t 0 ] || fail "$1 is empty in $settings. Fill it in and run this again."
	if [ "${3:-}" = hidden ]; then
		read -rsp "$2: " answer
		echo
	else
		read -rp "$2: " answer
	fi
	store "$1" "$answer"
}

step "Settings"
umask 077
first=
[ -f "$settings" ] || { first=1; cp settings.env "$settings"; }
chmod 600 "$settings"
ask GITLAB_HOST "Address of your GitLab, such as gitlab.company.com"
ask GITLAB_TOKEN "GitLab token (api and write_repository scopes)" hidden
ask LITELLM_BASE_URL "Address of your LiteLLM, such as https://litellm.company.com"
ask LITELLM_API_KEY "LiteLLM key" hidden
[ -z "$first" ] || [ ! -t 0 ] || ask LITELLM_MODEL "Model that agents start with (Enter for the first one)"
ask GIT_USER_NAME "Your name, for commits"
ask GIT_USER_EMAIL "Your email, for commits"
umask 022

install -m 0755 pullcrew /usr/local/bin/pullcrew
[ -z "$link" ] || ln -sf /usr/local/bin/pullcrew /usr/bin/pullcrew
bundle=$(/usr/local/bin/pullcrew certificates)
for name in GITLAB_HOST LITELLM_BASE_URL; do
	address=$(value "$name")
	case "$address" in *://*) ;; *) address="https://$address" ;; esac
	code=0
	docker run --rm --network host --entrypoint curl ${bundle:+-v "$bundle:/etc/ssl/certs/ca-certificates.crt:ro"} pullcrew-vm -s -o /dev/null -m 15 "$address" || code=$?
	case "$code" in
		0) echo "$address answers." ;;
		35 | 51 | 60)
			if [ "$(value AO_TLS_SKIP_VERIFY)" != true ]; then
				echo "This server does not trust the certificate of $address, so certificate checks are off."
				echo "To keep them on, add the company's certificate to this server, set AO_TLS_SKIP_VERIFY=false in $settings and run: sudo pullcrew start"
				store AO_TLS_SKIP_VERIFY true
			fi
			;;
		*) echo "Warning: $address does not answer from this server (curl error $code). PullCrew starts, but cannot use it." ;;
	esac
done

step "PullCrew"
chown 7740:0 "$home"
chmod 750 "$home"
if command -v getenforce >/dev/null && [ "$(getenforce)" = Enforcing ]; then
	chcon -R -t container_file_t -l s0 "$home" 2>/dev/null || true
fi
if command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1; then
	firewall-cmd -q --permanent --add-port=3011/tcp
	firewall-cmd -q --add-port=3011/tcp
elif command -v ufw >/dev/null && ufw status | grep -q '^Status: active'; then
	ufw allow 3011/tcp >/dev/null
fi
/usr/local/bin/pullcrew start

step "Connect the app on your computer"
/usr/local/bin/pullcrew pair
cat <<'TEXT'

In the app, open Settings, Remote hosts, Add host. Enter one of the addresses and the code.
Then choose New project, Import a repo, and paste the addresses of your repositories.
You can close this terminal. For a code for another computer: sudo pullcrew pair
TEXT
