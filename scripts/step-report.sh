#!/usr/bin/env bash
# Runs one ahto command of a workflow step and writes its output to the step summary as a code
# block with the exit code (the bundle probe of release.yml and the probe and doctor of
# ops-check.yml share it). Usage: scripts/step-report.sh <title> <ahto binary> <ahto args>...
# The summary is public to anyone who can read the run, and secret masking is not reliable
# there, so the Cloudflare account id, the endpoint and its host, the API token and the parent key id
# (AHTO_PUBLISH_R2_ACCOUNT_ID, AHTO_PUBLISH_S3_ENDPOINT, AHTO_PUBLISH_R2_API_TOKEN,
# AHTO_PUBLISH_R2_PARENT_KEY_ID, when set) are replaced by "***" before anything is written. A
# non-zero exit warns, prints the last 40 masked output lines to the job log (the summary is not
# readable through the API) and is returned, so the step's mark is honest.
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
# Masked in bash, never with sed or any command whose arguments would show a value in ps.
content="$(cat "$out")"
for v in "${AHTO_PUBLISH_S3_ENDPOINT:-}" "$host" "${AHTO_PUBLISH_R2_ACCOUNT_ID:-}" \
	"${AHTO_PUBLISH_R2_API_TOKEN:-}" "${AHTO_PUBLISH_R2_PARENT_KEY_ID:-}"; do
	if [ -n "$v" ]; then content="${content//"$v"/***}"; fi
done
printf '%s\n' "$content" >"$out"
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
	# The summary cannot be read through the API: the last lines of the (already masked) output go to the log too.
	echo "::group::$title: last 40 lines of output"
	tail -n 40 "$out"
	echo "::endgroup::"
fi
exit "$rc"
