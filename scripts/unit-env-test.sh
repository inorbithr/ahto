#!/usr/bin/env bash
# unit-env-test.sh proves scripts/unit-env.sh, the reader behind the deploy's readiness wait:
# with a stub systemctl (and a stub runuser, the way the deploy calls it) first on PATH, a unit
# value with a space, one with a *, a quote, a backslash and an empty one reach the command
# whole; a unit with EnvironmentFile=, an unknown escape or an element without NAME= is refused.
# Only stubs are used: the real systemctl and runuser are never called. Takes under 1 s.
# Run by `mise run deploy:env:test`.
# shellcheck disable=SC2154 # unitenv is set by unit_env
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin"
cat >"$tmp/bin/systemctl" <<'STUB'
#!/bin/sh
# systemctl show -p <prop> --value <unit>: prints $STUB_ENV or $STUB_FILES.
case $3 in
Environment) printf '%s\n' "$STUB_ENV" ;;
EnvironmentFiles) printf '%s\n' "${STUB_FILES:-}" ;;
*) exit 2 ;;
esac
STUB
cat >"$tmp/bin/runuser" <<'STUB'
#!/bin/sh
# runuser -u <user> -- <command...>
shift 3
exec "$@"
STUB
chmod +x "$tmp/bin/systemctl" "$tmp/bin/runuser"
export PATH="$tmp/bin:$PATH"
cd "$tmp" # a * must not glob into these files
touch "$tmp/one" "$tmp/two"
src=$(cd - >/dev/null && pwd)/scripts/unit-env.sh
# shellcheck source=/dev/null
. "$src"

# 1. A plain value, a space, a *, a quote, a backslash, an empty value, a raw tab, \$ and \`: each arrives whole
# through runuser and env, the way the deploy passes them.
# shellcheck disable=SC2089,SC2090 # the quotes are the point: they are systemd's own
STUB_ENV=$'AHTO_ENV=production "NOTE=a b  c" GLOB=* "Q=say \\"hi\\"" "BS=a\\\\b" EMPTY= "TAB=a\tb" "PW=a\\$b\\`c"'
# shellcheck disable=SC2090 # as above
export STUB_ENV
unit_env ahto
[[ ${#unitenv[@]} == 8 ]] || { echo "FAIL: ${#unitenv[@]} elements, want 8" >&2; exit 1; }
# shellcheck disable=SC2016 # the child shell expands these
got=$(runuser -u svc -- env "${unitenv[@]}" sh -c 'printf "[%s][%s][%s][%s][%s][%s][%s][%s]" "$AHTO_ENV" "$NOTE" "$GLOB" "$Q" "$BS" "$EMPTY" "$TAB" "$PW"')
# shellcheck disable=SC2016 # a literal $ and backtick are the point
want=$(printf '[production][a b  c][*][say "hi"][a\\b][][a\tb][a$b`c]')
[[ $got == "$want" ]] || { echo "FAIL: got $got, want $want" >&2; exit 1; }

# 2. No environment at all: an empty array, and env still runs.
STUB_ENV=''
unit_env ahto
[[ ${#unitenv[@]} == 0 ]] || { echo "FAIL: an empty Environment gave elements" >&2; exit 1; }

# 3. Refusals: EnvironmentFile=, an unknown escape, an unclosed quote, an element without NAME=.
refuse() { # refuse <why> : unit_env must fail and say so
	local out rc=0
	out=$(unit_env ahto 2>&1) || rc=$?
	[[ $rc != 0 && $out == unit-env:* ]] || { echo "FAIL: $1 was not refused: $out" >&2; exit 1; }
}
STUB_ENV='A=b' STUB_FILES='/etc/ahto/x.env (ignore_errors=no)' refuse "EnvironmentFile="
STUB_ENV='"A=\x41"' refuse "an unknown escape"
STUB_ENV='"A=b' refuse "an unclosed quote"
STUB_ENV='A=b notanassignment' refuse "an element without NAME="

# 4. The deploy reads the array, never an unquoted word-split string.
# shellcheck disable=SC2016 # a literal text
if grep -q '\$unitenv' "$(dirname "$src")/deploy.sh"; then echo "FAIL: deploy.sh splits \$unitenv" >&2; exit 1; fi
grep -q 'unit_env ahto' "$(dirname "$src")/deploy.sh" || { echo "FAIL: deploy.sh does not read the unit with unit_env" >&2; exit 1; }
echo "unit-env: ok"
