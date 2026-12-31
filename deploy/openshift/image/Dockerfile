# Build from the repository root after `npm run build:host` in frontend/:
#   docker build -f deploy/openshift/image/Dockerfile -t pullcrew .
ARG BASE_IMAGE=ubuntu:24.04@sha256:541f4bc68ba6724c7bbf055e3f8e9fd1be134f690a5521a22e7904249ed82f09
FROM ${BASE_IMAGE}

ARG NODE_VERSION=24.24.0
ARG GH_VERSION=2.88.0
ARG GLAB_VERSION=1.141.0
ARG CHROMIUM_REVISION=1784956
ARG AGENT_BROWSER_VERSION=0.45.0
ARG AGENTS="@opencode/cli@2.7.0 @anthropic-ai/claude-code@2.1.358 @openai/codex@0.180.0 @qwen-code/qwen-code@0.35.1 @kilocode/cli@7.11.3 @charmland/crush@1.2.1 @earendil-works/pi-coding-agent@1.12.0 bun@1.5.0 @victor-software-house/pi-acp@0.17.1"

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
	&& apt-get install -y --no-install-recommends \
		bash build-essential bubblewrap bzip2 ca-certificates curl file git git-lfs iproute2 jq less lsof nano \
		openssh-client patch procps python3 python3-dev python3-pip python3-venv ripgrep rsync tini tzdata unzip vim-tiny wget xz-utils zip \
		fonts-liberation fonts-noto-core fonts-noto-color-emoji \
		libasound2t64 libatk-bridge2.0-0t64 libatk1.0-0t64 libcairo2 libcups2t64 libdbus-1-3 libdrm2 libgbm1 libglib2.0-0t64 \
		libnspr4 libnss3 libpango-1.0-0 libx11-6 libxcb1 libxcomposite1 libxdamage1 libxext6 libxfixes3 libxkbcommon0 libxrandr2 \
		libsecret-1-0 postgresql-client \
	&& git lfs install --system \
	&& rm -rf /var/lib/apt/lists/*

RUN curl -fsSL "https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-x64.tar.xz" | tar -xJ -C /usr/local --strip-components=1 --exclude='*.md' --exclude=LICENSE \
	&& curl -fsSL "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_amd64.tar.gz" | tar -xz -C /usr/local --strip-components=1 --wildcards '*/bin/gh' \
	&& curl -fsSL "https://gitlab.com/gitlab-org/cli/-/releases/v${GLAB_VERSION}/downloads/glab_${GLAB_VERSION}_linux_amd64.tar.gz" | tar -xz -C /usr/local bin/glab \
	&& curl -fsSL -o /tmp/chromium.zip "https://storage.googleapis.com/chromium-browser-snapshots/Linux_x64/${CHROMIUM_REVISION}/chrome-linux.zip" \
	&& unzip -q /tmp/chromium.zip -d /tmp && mv /tmp/chrome-linux /opt/chromium && rm /tmp/chromium.zip

RUN npm install -g --no-fund --no-audit ${AGENTS} "agent-browser@${AGENT_BROWSER_VERSION}" pnpm yarn \
	&& rm -rf /usr/local/lib/node_modules/*/*/node_modules/*/*-musl \
	&& npm cache clean --force

ADD frontend/dist-host/ao-host-linux-x64.tar.gz /opt/pullcrew/
COPY deploy/openshift/image/ /opt/pullcrew/

# OpenShift runs the pod as a random user in group 0.
RUN rm /opt/pullcrew/Dockerfile \
	&& ln -s /opt/pullcrew/resources/daemon/ao /usr/local/bin/ao \
	&& ln -s /opt/pullcrew/programs/chromium /usr/local/bin/chromium \
	&& ln -s /opt/pullcrew/programs/chromium /usr/local/bin/google-chrome \
	&& git config --system --add safe.directory '*' \
	&& mkdir -p /data /run/pullcrew \
	&& chgrp -R 0 /data /run/pullcrew /etc/passwd \
	&& chmod -R g=u /data /run/pullcrew /etc/passwd

ENV HOME=/data/home \
	PULLCREW_RUN_DIR=/run/pullcrew \
	LANG=C.UTF-8 SHELL=/bin/bash \
	AO_PORT=3001 \
	AO_HARNESS_UPDATE_CHECKS=0 AO_VERSION_REFRESH=0 AO_TUI_VERSION_REFRESH=0 AO_UPDATE_WHEN_IDLE=0 AO_UPDATE_WHILE_RUNNING=0 AO_MANAGED_HARNESS_INSTALLS=0 \
	AO_TELEMETRY_REMOTE=off DO_NOT_TRACK=1 \
	DISABLE_AUTOUPDATER=1 DISABLE_TELEMETRY=1 DISABLE_ERROR_REPORTING=1 CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 \
	OPENCODE_DISABLE_AUTOUPDATE=1 OPENCODE_DISABLE_MODELS_FETCH=1 KILO_DISABLE_AUTOUPDATE=1 KILO_DISABLE_MODELS_FETCH=1 \
	CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1 CRUSH_DISABLE_METRICS=1 PI_OFFLINE=1 PI_SKIP_VERSION_CHECK=1 \
	NPM_CONFIG_UPDATE_NOTIFIER=false PIP_DISABLE_PIP_VERSION_CHECK=1 PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 PUPPETEER_SKIP_DOWNLOAD=1 \
	GH_NO_UPDATE_NOTIFIER=1 GLAB_CHECK_UPDATE=false \
	CHROME_BIN=/usr/local/bin/chromium PUPPETEER_EXECUTABLE_PATH=/usr/local/bin/chromium \
	AGENT_BROWSER_EXECUTABLE_PATH=/usr/local/bin/chromium AGENT_BROWSER_ARGS=--no-sandbox,--disable-dev-shm-usage

WORKDIR /data
USER 1001:0
EXPOSE 3011
ENTRYPOINT ["/usr/bin/tini", "--", "/opt/pullcrew/start.sh"]
