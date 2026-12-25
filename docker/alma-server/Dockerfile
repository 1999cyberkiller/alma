# alma-server in a container: the released Linux tarball (Node, the Go server,
# bun and uv are all in it) on Debian, run as an unprivileged user.
#
#   docker build --build-arg VERSION=0.4.778 -t alma-server docker/alma-server
#
# Published for linux/amd64 and linux/arm64 as ghcr.io/yetone/alma-server by
# yetone/alma-releases on every release. See compose.yaml for how to run it.

FROM debian:bookworm-slim

ARG VERSION
ARG TARGETARCH

# What the agent's shell commands usually reach for, plus tini as PID 1 so
# the shells and tools it starts are reaped and Ctrl-C/stop reaches them.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      bash ca-certificates curl git jq less openssh-client procps tini unzip xz-utils \
      fonts-dejavu-core \
 && rm -rf /var/lib/apt/lists/*

RUN test -n "$VERSION" || { echo "--build-arg VERSION=<x.y.z> is required" >&2; exit 1; } \
 && case "$TARGETARCH" in amd64|"") arch=x64 ;; arm64) arch=arm64 ;; *) echo "unsupported arch $TARGETARCH" >&2; exit 1 ;; esac \
 && curl -fsSL --retry 5 "https://github.com/yetone/alma-releases/releases/download/v${VERSION}/alma-server-${VERSION}-linux-${arch}.tar.gz" \
      | tar -xz -C /opt \
 && mv "/opt/alma-server-${VERSION}-linux-${arch}" /opt/alma-server \
 && ln -s /opt/alma-server/bin/alma-server /usr/local/bin/alma-server \
 && alma-server --version

# Everything the server keeps — threads, settings, provider keys
# (~/.local/share/astra-app) and the agents' own config in ~ — lives in the home
# directory, which is the one volume to keep.
RUN useradd --create-home --uid 1000 --shell /bin/bash alma
USER alma
WORKDIR /home/alma
ENV LANG=C.UTF-8 \
    ALMA_TOOL_APPROVAL=auto
VOLUME ["/home/alma"]

# The web UI and API on 127.0.0.1 (run with host networking, see compose.yaml),
# and the phone's direct connection on all interfaces.
EXPOSE 24001 23019

HEALTHCHECK --interval=30s --timeout=5s --start-period=60s \
  CMD curl -fsS http://127.0.0.1:${ALMA_PORT:-24001}/api/health >/dev/null || exit 1

ENTRYPOINT ["tini", "--", "alma-server"]
