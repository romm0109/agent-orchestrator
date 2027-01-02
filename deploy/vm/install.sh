#!/bin/bash
# Installs PullCrew on a Linux server with no internet, or updates it.
# PullCrew-linux.run unpacks the package and runs this.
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
mkdir -p "$home"
free=$(df -Pk "$home" | awk 'NR == 2 { print int($4 / 1048576) }')
need=20
[ ! -f "$settings" ] || need=10
[ "$free" -ge "$need" ] || fail "$home has $free GB free. PullCrew needs $need GB, and more for your projects."

# Docker's network messages would cover this output on the server's own screen.
if [ "$(cut -f1 /proc/sys/kernel/printk)" -gt 4 ]; then
	echo 'kernel.printk = 4 4 1 7' > /etc/sysctl.d/90-pullcrew.conf
	echo '4 4 1 7' 2>/dev/null > /proc/sys/kernel/printk || true
fi

step "Checking that the files were copied whole"
sha256sum --quiet -c SHA256SUMS || fail "a file is damaged. Copy or download PullCrew again."

install_docker() {
	command -v systemctl >/dev/null || fail "this server has no systemd, which starts Docker. Install Docker yourself and run this again."
	if ! command -v iptables >/dev/null; then
		mkdir -p /usr/local/lib/pullcrew-iptables
		cp -r iptables/. /usr/local/lib/pullcrew-iptables/
		install -m 0755 iptables/iptables /usr/local/bin/iptables
		ln -sf iptables /usr/local/bin/ip6tables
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

install -m 0755 pullcrew /usr/local/bin/pullcrew
[ -z "$link" ] || ln -sf /usr/local/bin/pullcrew /usr/bin/pullcrew
mkdir -p /etc/pullcrew
[ -f "$settings" ] || install -m 0600 settings.env "$settings"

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

In the PullCrew app, open Settings, Remote hosts, Add host. Enter the address and the code.
The app then asks for your GitLab and your AI. You can close this terminal.
TEXT
