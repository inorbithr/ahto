# The image people run: ahto serve, the web app and the API, in one container.
#
#   docker buildx build -f deploy/docker/Dockerfile --build-arg AHTO_VERSION=v0.1.8 -t ahto .
#   mise run docker:build            # the same, for this machine's architecture
#   docker run --rm -p 127.0.0.1:8080:8080 -v ahto-data:/data ahto   # tini is PID 1, no --init needed
#
# Not ci/Dockerfile: that one is the CI job's tool image. The context is the repository root
# (deploy/docker/Dockerfile.dockerignore keeps .git, packages and build output out of it).
# The build is the release's: the web app is built once (the job web-app of
# .github/workflows/release.yml), then scripts/build.sh links a static musl binary with
# AHTO_STATIC=1 and mimalloc in the pinned Alpine Go image, as the Linux release does
# (atlas/adr/0008). So the binary in the image is the one a release ships for that arch.
#
# Another image of ahto (a lighter build, a service image) goes beside this file, in
# deploy/docker/<name>/Dockerfile or Dockerfile.<name>, with its own ignore file.

# The web app, embedded by scripts/build.sh. README.md and docs/ are read by the docs pages.
# Pinned by digest, as release.yml pins its images. Node 24 and pnpm 12.9.1 are mise.toml's.
FROM --platform=$BUILDPLATFORM node:24-alpine@sha256:da569d43a16b0fb87cfd57abdbf55e8bf7175a19683ebca4328bbddb68061a4c AS web
RUN corepack enable && corepack prepare pnpm@12.9.1 --activate
WORKDIR /src/ui/app
COPY ui/app/package.json ui/app/pnpm-lock.yaml ui/app/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY ui/app ./
COPY README.md /src/README.md
COPY docs /src/docs
# The context has no .git: the time the web app shows comes in as this argument (vite.config.ts).
ARG SOURCE_DATE_EPOCH
RUN pnpm build && test -f dist/index.html

# The binary: the same Go image, packages and build script as the Linux release.
FROM golang:1.27.5-alpine@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS build
# mimalloc2-dev is pinned by name and version: plain mimalloc-dev follows the Alpine release and
# became mimalloc v3 in Alpine 3.25 (see scripts/build-linux.sh). build.sh fails when it is not linked. git is for scripts/version.sh, which AHTO_VERSION replaces.
RUN apk add --no-cache build-base git mimalloc2-dev=2.5.2-r0
ARG AHTO_VERSION=dev
ENV AHTO_VERSION=${AHTO_VERSION} AHTO_STATIC=1 AHTO_MALLOC_LIB=/usr/lib/libmimalloc.a
WORKDIR /src
COPY go.mod go.sum ./
# Each local replace of go.mod: the download reads its go.mod (TestImageCopiesLocalModules).
COPY third_party/xid third_party/xid
COPY third_party/tree-sitter-swift third_party/tree-sitter-swift
RUN go mod download
COPY . .
COPY --from=web /src/ui/app/dist ui/app/dist
RUN scripts/build.sh && test -x dist/ahto
# The licence files of the image, /usr/share/doc/ahto, as a release archive carries them.
RUN go run ./src/licences -binary dist/ahto -musl -mimalloc -out /licences/THIRD_PARTY_LICENSES.txt \
	&& cp LICENSE NOTICE /licences/

# The runtime: Alpine, not distroless or scratch, because crawling runs the git program
# and https remotes need CA certificates. Alpine 3.24 has git 2.54.1, with the fix for
# CVE-2026-111760; 3.22 stayed on 2.49.1 without it. The binary is static, so nothing else is needed.
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS base
ARG AHTO_VERSION=dev
LABEL org.opencontainers.image.title="ahto" \
	org.opencontainers.image.description="ahto: the code and its history as data, with a gateway, an MCP server and a web app" \
	org.opencontainers.image.source="https://github.com/inorbithr/ahto" \
	org.opencontainers.image.url="https://ahto.dev" \
	org.opencontainers.image.documentation="https://github.com/inorbithr/ahto/blob/main/docs/getting-started.md" \
	org.opencontainers.image.licenses="Apache-2.0" \
	org.opencontainers.image.version="${AHTO_VERSION}"
# tini is PID 1 (see ENTRYPOINT): it reaps zombies (the git processes a crawl starts and an
# orphan leaves) and forwards SIGTERM and SIGINT to ahto. Pinned to the version Alpine 3.24
# ships; apk checks the package signature and checksum. It is /sbin/tini.
RUN apk add --no-cache git ca-certificates tini=0.19.0-r3 \
	&& addgroup -S -g 10001 ahto \
	&& adduser -S -u 10001 -G ahto -h /data -s /sbin/nologin ahto \
	&& install -d -o ahto -g ahto -m 0711 /data
# The stages below add the binary, the only thing that differs between the targets.
# Everything ahto writes (the lake, settings, keys) is under /data, one volume. The gateway
# listens on all addresses of the container; the network it is published to decides who
# reaches it, so publish it on 127.0.0.1 (docs/getting-started.md). protocol.allow_remote
# is what lets a non-loopback address and a forwarded Host in. It has no sign-in.
# The debugger is closed with it. To take telemetry from other hosts, set both
# AHTO_DEBUG_INGEST_LISTEN=0.0.0.0:4318 and one of AHTO_DEBUG_INGEST_TOKEN_FILE or
# AHTO_DEBUG_INGEST_TOKEN_ENV (the name of a variable that holds the token) at run time
# and publish 4318. Nothing is set here, so the image is closed unless the operator asks.
# AHTO_PROTOCOL_ADMIN_LISTEN is the admin listener: 127.0.0.1 inside the container, P2PService
# only, so `docker exec ... ahto p2p status` works with no sign-in (atlas/rfc/0014). It is
# not in EXPOSE, the compose file or the chart, and it refuses a non-loopback address.
ENV HOME=/data \
	XDG_DATA_HOME=/data/share \
	XDG_CONFIG_HOME=/data/config \
	AHTO_PROTOCOL_ALLOW_REMOTE=true \
	AHTO_PROTOCOL_ADMIN_LISTEN=127.0.0.1:8081
USER ahto
WORKDIR /data
VOLUME /data
EXPOSE 8080
# /healthz answers when the process is up (src/protocol/http.go), at once after a start: the port opens
# before the heads are loaded and /readyz says 503 until they are. busybox wget is in Alpine.
HEALTHCHECK --interval=30s --timeout=3s --start-period=150s --retries=3 \
	CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/sbin/tini", "--", "ahto"]
CMD ["serve", "--listen", "0.0.0.0:8080"]

# Target release (no compiler, no emulation, a minute): the Linux archive a release already
# published for this architecture. release.yml's job image builds it for amd64 and arm64.
# The archive is dist/ahto-linux-<arch>.tar.gz (scripts/assets.txt) holding ahto-linux-<arch>/ with
# ahto and the licence files.
#   docker buildx build -f deploy/docker/Dockerfile --target release --build-arg AHTO_VERSION=v0.1.8 .
FROM scratch AS released
ARG TARGETARCH
ADD dist/ahto-linux-${TARGETARCH}.tar.gz /

FROM base AS release
ARG TARGETARCH
# LICENSE, NOTICE and THIRD_PARTY_LICENSES.txt. A pattern, because an archive up to v0.2.12 holds none of
# them and the chart's test builds this image from the last published one. In a new archive none can be
# missing: scripts/build.sh fails first.
COPY --from=released /ahto-linux-${TARGETARCH}/[LNT]* /usr/share/doc/ahto/
COPY --from=released /ahto-linux-${TARGETARCH}/ahto /usr/local/bin/ahto

# Target claude-release and claude-source: the same image plus the claude program, so
# `agents.enabled` runs on a gateway in a container (atlas/studies/0065). Not the default
# image: it is about 300 MB larger, and the program is the vendor's, not ours.
#   docker buildx build -f deploy/docker/Dockerfile --target claude-release --build-arg AHTO_VERSION=v0.1.8 .
# The program is the vendor's musl build (linux-<arch>-musl of claude-code-releases), a static
# download pinned by version and by the SHA-256 of its manifest.json, checked here with
# sha256sum -c. Bump all three together from
# https://downloads.claude.ai/claude-code-releases/<version>/manifest.json.
# Only bash is added: the CLI needs bash or zsh, and Alpine has neither.
FROM base AS claude-dl
ARG TARGETARCH
ARG CLAUDE_VERSION=2.1.341
ARG CLAUDE_SHA256_AMD64=bd00dbb28f91edc146c12fd09b42ec88b6349acabd66c84af3716574504ddc34
ARG CLAUDE_SHA256_ARM64=56adde4a2258329a7bc9693e44075277d64236a6c5becf6202adc5cd51728494
USER root
RUN set -eu; \
	case "$TARGETARCH" in amd64) a=x64; sum=$CLAUDE_SHA256_AMD64;; arm64) a=arm64; sum=$CLAUDE_SHA256_ARM64;; *) echo "no claude build for $TARGETARCH" >&2; exit 1;; esac; \
	wget -q -O /claude "https://downloads.claude.ai/claude-code-releases/${CLAUDE_VERSION}/linux-${a}-musl/claude"; \
	echo "${sum}  /claude" | sha256sum -c -; \
	chmod 0755 /claude

# The agent user: the claude program runs as it, never as ahto (agents.run_as, RFC 0028).
# ahto owns the node key, the write token and the sessions in /data; this user cannot read
# them, and its home, /data/agent, on the same volume, holds the sign-in. The image makes the
# home here, as root, owned by agent, 0700 (a new volume copies it); the gateway never makes,
# chmods or chowns it, and refuses a run when it is a link, a file or not agent's. A volume
# made by another image needs it made once as root (docs/agents.md). The gateway needs
# CAP_SETUID and CAP_SETGID to start the program as this user, and CAP_CHOWN for the run's own
# folder and MCP file: the file capabilities set below, which a container started with
# --cap-drop or --security-opt no-new-privileges takes away, and no run then starts.
# /etc/claude-code/managed-settings.json is root-owned: the version stays the pinned one.
FROM base AS claude-agent
USER root
RUN apk add --no-cache bash \
	&& addgroup -S -g 10002 agent \
	&& adduser -S -u 10002 -G agent -h /data/agent -s /sbin/nologin agent \
	&& install -d -o agent -g agent -m 0700 /data/agent \
	&& install -d /etc/claude-code \
	&& printf '{"env":{"DISABLE_UPDATES":"1","DISABLE_AUTOUPDATER":"1"}}\n' > /etc/claude-code/managed-settings.json
COPY --from=claude-dl /claude /usr/local/bin/claude
ENV AHTO_AGENTS_RUN_AS=agent

# The ahto binary carries the capabilities, set in a stage of its own so the binary is not
# copied into a second layer (BuildKit keeps the file capability through COPY --from). It is
# root:ahto 0750: the agent user is outside the group ahto, so it cannot start the binary and
# never holds the capabilities. Ownership and mode are set before setcap (a chown drops file
# capabilities) and given again, with the same flags, in the final COPY.
FROM base AS claude-cap-release
ARG TARGETARCH
USER root
RUN apk add --no-cache libcap-setcap
COPY --from=released /ahto-linux-${TARGETARCH}/ahto /usr/local/bin/ahto
RUN chown root:ahto /usr/local/bin/ahto && chmod 0750 /usr/local/bin/ahto \
	&& setcap cap_setuid,cap_setgid,cap_chown+ep /usr/local/bin/ahto

FROM base AS claude-cap-source
USER root
RUN apk add --no-cache libcap-setcap
COPY --from=build /src/dist/ahto /usr/local/bin/ahto
RUN chown root:ahto /usr/local/bin/ahto && chmod 0750 /usr/local/bin/ahto \
	&& setcap cap_setuid,cap_setgid,cap_chown+ep /usr/local/bin/ahto

FROM claude-agent AS claude-release
ARG TARGETARCH
COPY --from=released /ahto-linux-${TARGETARCH}/[LNT]* /usr/share/doc/ahto/
COPY --from=claude-cap-release --chown=root:ahto --chmod=0750 /usr/local/bin/ahto /usr/local/bin/ahto
USER ahto

FROM claude-agent AS claude-source
COPY --from=build /licences/ /usr/share/doc/ahto/
COPY --from=claude-cap-source --chown=root:ahto --chmod=0750 /usr/local/bin/ahto /usr/local/bin/ahto
USER ahto

# Target source, the default and the last stage: the binary built above.
FROM base AS source
COPY --from=build /licences/ /usr/share/doc/ahto/
COPY --from=build /src/dist/ahto /usr/local/bin/ahto
