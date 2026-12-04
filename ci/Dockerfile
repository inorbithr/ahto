# The image ahto's CI job runs in: the Go tools of mise.toml, and Go's module, build and
# lint caches warmed at the commit the image was built from. A CI run then keeps only the
# cache entries this image lacks (ci/cache-delta.sh), not the whole cache.
#
#   docker buildx build -f ci/Dockerfile --secret id=github_token,env=GITHUB_TOKEN .
#
# The build context is the repository root, with .git (.dockerignore keeps out build
# output, packages and local secrets). .github/workflows/ci-image.yml builds and pushes it.
# The layers go from the rarest change to the most frequent: system packages, mise, the
# tools (mise.toml and mise.lock), then the repository and the warm caches. A change to the
# source rebuilds only the last layer.

FROM ubuntu:26.04@sha256:d66b366dac61b575bee2aef07e9c26e8070096fbe84a3d4d3eb0da069b5d76db

# A failing command anywhere in a pipe fails the step.
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]

# build-essential is the C toolchain cgo needs (DuckDB, the race detector); zstd and unzip
# unpack tool archives; gnupg, gpgv and python3 are what scripts/apt-probe-test.sh signs and
# serves with. The base image is pinned by digest; the packages follow its release.
# A GitHub container job checks out the repository as another user than root, so git
# trusts every directory here (Go stamps the VCS state, gitleaks reads the history).
# hadolint ignore=DL3008
RUN apt-get update \
	&& apt-get install -y --no-install-recommends \
		build-essential ca-certificates curl git gnupg gpgv python3 unzip zstd \
	&& rm -rf /var/lib/apt/lists/* \
	&& git config --system --add safe.directory '*'

# Nothing lives under HOME: a GitHub container job sets HOME=/github/home.
# node and pnpm are CI tools too: the `ui` check typechecks, builds and tests ui/app.
ENV MISE_DATA_DIR=/opt/mise \
	MISE_YES=1 \
	MISE_TRUSTED_CONFIG_PATHS=/ \
	GOCACHE=/opt/go/cache \
	GOMODCACHE=/opt/go/mod \
	GOLANGCI_LINT_CACHE=/opt/go/lint \
	PATH=/opt/mise/shims:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

# mise from its release tarball, checked against the SHA-256 its release lists in
# SHASUMS256.txt (copied here, so a changed asset fails the build).
ARG MISE_VERSION=2026.11.14
ARG MISE_SHA256_X64=42a3ff51c24b4315d679a07bbc598e299dda12fea0dfc0d6f90a543495834831
ARG MISE_SHA256_ARM64=6afd537b39e2b1fe6594d4448318293d7e8c85469cbb51a6a01b28a6f26fbaf5
ARG TARGETARCH
RUN case "${TARGETARCH:-amd64}" in \
		amd64) arch=x64; sum="$MISE_SHA256_X64" ;; \
		arm64) arch=arm64; sum="$MISE_SHA256_ARM64" ;; \
		*) echo "no mise for $TARGETARCH" >&2; exit 1 ;; \
	esac; \
	curl -fsSL -o /tmp/mise.tar.gz \
		"https://github.com/jdx/mise/releases/download/v${MISE_VERSION}/mise-v${MISE_VERSION}-linux-${arch}.tar.gz"; \
	echo "${sum}  /tmp/mise.tar.gz" | sha256sum -c -; \
	tar -xzf /tmp/mise.tar.gz -C /tmp; \
	install -m 0755 /tmp/mise/bin/mise /usr/local/bin/mise; \
	rm -rf /tmp/mise /tmp/mise.tar.gz; \
	mise --version

# The tools, at the versions and checksums of mise.toml and mise.lock. mise downloads from
# GitHub; the token is a BuildKit secret, so it never lands in a layer.
WORKDIR /opt/ci/tools
COPY mise.toml mise.lock ./
RUN --mount=type=secret,id=github_token,env=GITHUB_TOKEN \
	CI=true MISE_CACHE_DIR=/tmp/mise-cache mise install; \
	mise ls --current; \
	rm -rf /tmp/mise-cache /root/.cache /root/.local /root/go

# Warm the caches at this commit. The repository sits where a GitHub container job checks
# it out (/__w/<repo>/<repo>), because Go keys the build of a module's own packages by
# their directory. `check mtime` sets each tracked file's mtime to its last commit, as CI
# does, so test cache keys match. A failing gate must not fail the image: what it compiled
# is cached all the same, and --continue-on-error lets the other gates warm their caches
# when one fails (without it a red lint stops the tests). The failure is not hidden: it is
# printed above and again as a WARNING line. CI=true runs check:all with mise's own jobs,
# as the CI jobs do, instead of the local cap. `mise run build` warms the -trimpath build of scripts/build.sh,
# which `mise run ci` runs after the gate. Then the repository goes, and the lists of the
# image's own cache files stay for ci/cache-delta.sh.
ARG REPO_DIR=/__w/ahto/ahto
WORKDIR $REPO_DIR
COPY . .
RUN go run ./entrypoint/check mtime || true; \
	go mod download; \
	go build ./... || true; \
	CI=true mise run --continue-on-error check:all \
		|| echo "WARNING: check:all failed (see above); the image keeps the caches it warmed" >&2; \
	mise run build || true; \
	rm -rf /__w /root/.cache /root/.local /root/go /tmp/*; \
	mkdir -p /opt/ci; \
	find "$GOCACHE" -type f -printf '%P\n' | LC_ALL=C sort >/opt/ci/gocache.list; \
	find "$GOLANGCI_LINT_CACHE" -type f -printf '%P\n' | LC_ALL=C sort >/opt/ci/lintcache.list; \
	test -s /opt/ci/gocache.list; \
	test -s /opt/ci/lintcache.list; \
	wc -l /opt/ci/gocache.list /opt/ci/lintcache.list; \
	du -sh "$GOCACHE" "$GOMODCACHE" "$GOLANGCI_LINT_CACHE" "$MISE_DATA_DIR"

# The delta script next to the lists it reads, so a job uses the one of its image.
COPY --chmod=0755 ci/cache-delta.sh /opt/ci/cache-delta.sh
WORKDIR /
