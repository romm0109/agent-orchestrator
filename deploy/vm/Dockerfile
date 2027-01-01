# The OpenShift image with the Docker client, so that it can start the workers'
# containers on the server's own Docker. build.sh builds it.
FROM docker:29-cli AS docker
FROM pullcrew
COPY --from=docker /usr/local/bin/docker /usr/local/bin/docker
COPY --from=docker /usr/local/libexec/docker/cli-plugins/docker-buildx /usr/local/libexec/docker/cli-plugins/docker-buildx
ENV AO_DOCKER_MODE=on
