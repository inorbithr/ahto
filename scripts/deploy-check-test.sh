#!/usr/bin/env bash
# deploy-check-test.sh proves the guard of scripts/deploy-check.sh (`ansible-guard`, issue 1803):
# with a fake mise shims directory first on PATH, whose uv and ansible tools call themselves
# the way a shim of an uninstalled mise tool does, the guard exits non-zero within 5 s and names
# the tool; with real binaries behind the shims it passes and leaves no shims directory on PATH.
# Only fake shims are used: the real mise is never called. A runaway fake stops itself at a depth
# of 20. It also proves `cloudflare-ranges` (#1822) on lists made here, no network: the same ranges
# pass, a new or a dropped range fails and is named, and a list that is missing, empty or a web page
# is refused. Takes about 1 s. Run by `mise run deploy:check:test`.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/shims" "$tmp/real" "$tmp/empty"
tools="uv yamllint ansible-lint ansible-playbook ansible-galaxy"
for t in $tools; do
	# A recursing shim: calls itself again until a depth cap, counting in a file.
	cat >"$tmp/shims/$t" <<SHIM
#!/bin/sh
echo x >>"$tmp/calls"
[ "\$(wc -l <"$tmp/calls")" -lt 20 ] || exit 99
exec "$tmp/shims/$t" "\$@"
SHIM
	chmod +x "$tmp/shims/$t"
	printf '#!/bin/sh\nexit 0\n' >"$tmp/real/$t"
	chmod +x "$tmp/real/$t"
done
base="/usr/bin:/bin"

run_guard() { # run_guard <PATH> : sets rc and out; fails the test if it takes over 5 s
	local start=$SECONDS
	rc=0
	out=$(PATH=$1 bash scripts/deploy-check.sh ansible-guard 2>&1) || rc=$?
	[ $((SECONDS - start)) -le 5 ] || { echo "FAIL: the guard took over 5 s" >&2; exit 1; }
}

# 1. Only the recursing shims: refused at once, no shim was run.
run_guard "$tmp/shims:$base"
[ "$rc" != 0 ] || { echo "FAIL: the guard passed with only shims" >&2; exit 1; }
case $out in *"uv is not installed as a real binary outside the mise shims"*) ;; *) echo "FAIL: no clear message: $out" >&2; exit 1 ;; esac
[ ! -e "$tmp/calls" ] || { echo "FAIL: a shim was run" >&2; exit 1; }

# 2. Shims first, real binaries after: the real ones are found, the shims never run.
run_guard "$tmp/shims:$tmp/real:$base"
[ "$rc" = 0 ] || { echo "FAIL: the guard refused real binaries: $out" >&2; exit 1; }
[ ! -e "$tmp/calls" ] || { echo "FAIL: a shim was run" >&2; exit 1; }

# 3. One tool missing behind the shims: refused, naming it.
rm "$tmp/real/yamllint"
run_guard "$tmp/shims:$tmp/real:$base"
[ "$rc" != 0 ] || { echo "FAIL: the guard passed without yamllint" >&2; exit 1; }
case $out in *"yamllint is not installed"*) ;; *) echo "FAIL: no message for yamllint: $out" >&2; exit 1 ;; esac

# 4. A link to mise is a shim too.
ln -s "$tmp/shims/uv" "$tmp/empty/mise"
rm -rf "$tmp/real"; mkdir "$tmp/real"; ln -s "$tmp/empty/mise" "$tmp/real/uv"
run_guard "$tmp/real:$base"
[ "$rc" != 0 ] || { echo "FAIL: the guard accepted a link to mise" >&2; exit 1; }

# 5. The Cloudflare ranges. The stub lists start as the role's own, IPv4 and IPv6 apart, without a last newline.
ranges() { sed -n '/^ahto_cloudflare_ranges:/,/^ahto_allow_remote:/s/^  - //p' deploy/ansible/roles/ahto/defaults/main.yml; }
same() { printf '%s' "$(ranges | grep -v :)" >"$tmp/v4"; printf '%s' "$(ranges | grep :)" >"$tmp/v6"; }
run_ranges() { # run_ranges <want exit> <text the output must carry>
	rc=0
	out=$(PATH=$base CF_RANGES_V4=file://$tmp/v4 CF_RANGES_V6=file://$tmp/v6 bash scripts/deploy-check.sh cloudflare-ranges 2>&1) || rc=$?
	[ "$rc" = "$1" ] || { echo "FAIL: cloudflare-ranges: exit $rc, want $1: $out" >&2; exit 1; }
	case $out in *"$2"*) ;; *) echo "FAIL: cloudflare-ranges: no '$2' in: $out" >&2; exit 1 ;; esac
}
same; run_ranges 0 "cloudflare-ranges: ok ($(ranges | grep -c .) ranges"
same; printf '\n198.51.100.0/24\n' >>"$tmp/v4"; run_ranges 1 "+ 198.51.100.0/24"
same; printf '\n2001:db8::/32\n' >>"$tmp/v6"; run_ranges 1 "+ 2001:db8::/32"
same; gone=$(sed -n 1p "$tmp/v4"); sed 1d "$tmp/v4" >"$tmp/v4.new"; mv "$tmp/v4.new" "$tmp/v4"; run_ranges 1 "- $gone"
same; : >"$tmp/v6"; run_ranges 2 "is empty"
same; echo '<html>Attention Required</html>' >"$tmp/v4"; run_ranges 2 "is not a list of ranges"
same; rm "$tmp/v6"; run_ranges 2 "could not read"
echo "deploy-check-test: ok (the guard refuses shims within 5 s and passes real binaries; the Cloudflare ranges check names each difference)"
