# shellcheck shell=bash
# dev-limits.sh caps the memory of a development gateway. Source it, do not run it:
#   . scripts/lib/dev-limits.sh && dev_limits
# The defaults of a gateway (query_memory 50% of RAM, a Go soft limit of 75% of RAM less that,
# search_memory 1GiB) suit a server, not a laptop with a lake of large repositories: a dev
# gateway reached 20 GB there (atlas/studies/0007-demo-server.md, 2026-12-07). The settings are
# the ones `ahto config` shows, set through their own AHTO_* variables (docs/configuration.md);
# a value already in the environment is kept, so the caller raises any of them.

dev_limits() {
	: "${GOMEMLIMIT:=2GiB}"
	: "${AHTO_LAKE_LIMITS_QUERY_MEMORY:=2GB}"
	: "${AHTO_LAKE_LIMITS_SEARCH_MEMORY:=512MiB}"
	export GOMEMLIMIT AHTO_LAKE_LIMITS_QUERY_MEMORY AHTO_LAKE_LIMITS_SEARCH_MEMORY
	echo "[dev] memory limits: GOMEMLIMIT=$GOMEMLIMIT, lake.limits.query_memory=$AHTO_LAKE_LIMITS_QUERY_MEMORY, lake.limits.search_memory=$AHTO_LAKE_LIMITS_SEARCH_MEMORY." \
		"Raise one by exporting it before this command (GOMEMLIMIT, AHTO_LAKE_LIMITS_QUERY_MEMORY, AHTO_LAKE_LIMITS_SEARCH_MEMORY)."
}
