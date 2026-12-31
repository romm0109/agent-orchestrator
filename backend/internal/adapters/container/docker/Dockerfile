ARG NODE_VERSION=22
FROM node:${NODE_VERSION}-bookworm-slim
ARG AGENT_UID
ARG AGENT_GID
ARG GH_VERSION
ARG GLAB_VERSION
RUN apt-get update \
	&& apt-get install -y --no-install-recommends bzip2 ca-certificates curl git jq less libdbus-1-3 libgomp1 libsecret-1-0 libxcb1 procps python3 ripgrep unzip xz-utils \
	&& rm -rf /var/lib/apt/lists/*
RUN curl -fsSL "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_$(dpkg --print-architecture).tar.gz" \
	| tar -xz -C /opt \
	&& ln -s /opt/gh_*/bin/gh /opt/gh \
	&& printf '%s\n' '#!/bin/sh' \
		'if [ -z "$GH_TOKEN" ] && [ -r "$AO_GH_TOKEN_FILE" ]; then GH_TOKEN=$(cat "$AO_GH_TOKEN_FILE"); export GH_TOKEN; fi' \
		'exec /opt/gh "$@"' > /usr/local/bin/gh \
	&& chmod 0755 /usr/local/bin/gh
RUN curl -fsSL "https://gitlab.com/gitlab-org/cli/-/releases/v${GLAB_VERSION}/downloads/glab_${GLAB_VERSION}_linux_$(dpkg --print-architecture).tar.gz" \
	| tar -xz -C /usr/local bin/glab
RUN userdel -r node 2>/dev/null; \
	groupadd -o -g "${AGENT_GID}" agent \
	&& if [ "${AGENT_UID}" = 0 ]; then mkdir -p /home/agent; else useradd -o -M -d /home/agent -s /bin/bash -u "${AGENT_UID}" -g "${AGENT_GID}" agent; fi \
	&& mkdir -p /home/agent/.cache /home/agent/.config \
	&& chown -R "${AGENT_UID}:${AGENT_GID}" /home/agent
ARG AGENT_INSTALL
RUN sh -euc "$AGENT_INSTALL"
ENV HOME=/home/agent LANG=C.UTF-8 SHELL=/bin/bash DISABLE_AUTOUPDATER=1
USER ${AGENT_UID}:${AGENT_GID}
