#!/bin/sh
# Fails unless the argument is a release tag: v<major>.<minor>.<patch>, with an optional
# pre-release suffix of letters, digits, dots and hyphens. The release scripts take the tag from
# the workflow's environment and put it in file names, sed programs and API fields, so they all
# check it here first.
set -eu
case "${1:-}" in
v[0-9]*.[0-9]*.[0-9]*) ;;
*) echo "checktag.sh: '${1:-}' is not a release tag (vX.Y.Z)" >&2; exit 1 ;;
esac
case "${1#v}" in
*[!0-9A-Za-z.-]*) echo "checktag.sh: '$1' holds characters a release tag does not" >&2; exit 1 ;;
esac
