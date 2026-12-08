#!/usr/bin/env bash
# Runs one ahto command of a workflow step and writes its output to the step summary as a code
# block with the exit code (the bundle probe of release.yml and the probe and doctor of
# ops-check.yml share it). Usage: scripts/step-report.sh <title> <ahto binary> <ahto args>...
# The summary is public to anyone who can read the run, and secret masking is not reliable
# there, so the Cloudflare account id and the endpoint host (AHTO_PUBLISH_R2_ACCOUNT_ID,
# AHTO_PUBLISH_S3_ENDPOINT, when set) are replaced by "***" before anything is written. A
# non-zero exit warns and is returned, so the step's mark is honest.
set -uo pipefail
title="${1:?usage: step-report.sh <title> <ahto binary> <ahto args>...}"
bin="${2:?usage: step-report.sh <title> <ahto binary> <ahto args>...}"
shift 2
summary="${GITHUB_STEP_SUMMARY:-/dev/null}"
out="$(mktemp)"
trap 'rm -f "$out"' EXIT
rc=0
"$bin" "$@" >"$out" 2>&1 || rc=$?
host="${AHTO_PUBLISH_S3_ENDPOINT:-}"
host="${host#*://}"
host="${host%%/*}"
for v in "${AHTO_PUBLISH_S3_ENDPOINT:-}" "$host" "${AHTO_PUBLISH_R2_ACCOUNT_ID:-}"; do
	if [ -n "$v" ]; then
		esc="$(printf '%s' "$v" | sed 's/[][\.*^$/|]/\\&/g')"
		sed -i.bak "s|$esc|***|g" "$out" && rm -f "$out.bak"
	fi
done
{
	echo "### $title"
	echo
	echo '```'
	cat "$out"
	echo '```'
	echo
	echo "Exit code: $rc"
} >>"$summary"
if [ "$rc" -ne 0 ]; then
	echo "::warning::$title: exit $rc; see the step summary"
fi
exit "$rc"
