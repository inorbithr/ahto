#!/usr/bin/env bash
# deploy-check-test.sh proves the guard of scripts/deploy-check.sh (`ansible-guard`, issue 1803):
# with a fake mise shims directory first on PATH, whose uv and ansible tools call themselves
# the way a shim of an uninstalled mise tool does, the guard exits non-zero within 5 s and names
# the tool; with real binaries behind the shims it passes and leaves no shims directory on PATH.
# Only fake shims are used: the real mise is never called. A runaway fake stops itself at a depth
# of 20. It also proves `cloudflare-ranges` (#1822) on lists made here, no network: the same ranges
# pass, a new or a dropped range fails and is named, and a list that is missing, empty or a web page
# is refused. And it proves the container setup of `ansible-docker` (#1727) with a fake docker that
# runs the real start command against fake apt-get and pip: no container, no network, no sleeping.
# A download that fails once passes; one that always fails ends red with the log; a container that
# stops ends the wait at once. Takes about 3 s. Run by `mise run deploy:check:test`.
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

# 6. ansible-docker's setup. FAIL_STEP names the step that fails (pull, update, install, pip, galaxy,
# or dies: the container stops at the third poll) and FAIL_TIMES how often. The fake docker runs the
# start command itself, with its paths moved under $S; host and container sleeps only get counted.
mkdir -p "$tmp/host" "$tmp/ctr"
cat >"$tmp/ctr/flaky" <<'FAKE'
#!/bin/bash
# flaky <step>: counts the call in $S and exits 1 while the step is meant to fail.
echo x >>"$S/n.$1"
[ "$FAIL_STEP" = "$1" ] && [ "$(wc -l <"$S/n.$1")" -le "$FAIL_TIMES" ] || exit 0
echo "E: fake $1 failure" >&2
exit 1
FAKE
cat >"$tmp/ctr/apt-get" <<'FAKE'
#!/bin/bash
case " $* " in
*" update "*)
	# As the real one: a half-failed update exits 0 unless Error-Mode=any.
	flaky update && exit 0
	case "$*" in *APT::Update::Error-Mode=any*) exit 100 ;; esac ;;
*) [ "$(wc -l <"$S/n.update")" -gt "$([ "$FAIL_STEP" = update ] && echo "$FAIL_TIMES" || echo 0)" ] && flaky install && : >"$S/apt" || exit 100 ;;
esac
FAKE
cat >"$tmp/ctr/python3" <<'FAKE'
#!/bin/bash
[ -e "$S/apt" ] || { echo "python3: not installed" >&2; exit 127; }
mkdir -p "$S/v/bin"
printf '#!/bin/bash\nflaky pip && : >"$S/ansible"\n' >"$S/v/bin/pip"
chmod +x "$S/v/bin/pip"
FAKE
# shellcheck disable=SC2016 # the fakes expand $S, not this script
{
	printf '#!/bin/bash\n[ -e "$S/apt" ]\n' >"$tmp/ctr/init"
	printf '#!/bin/bash\necho x >>"$S/n.ctr-sleep"\n' >"$tmp/ctr/sleep"
	printf '#!/bin/bash\necho x >>"$S/n.host-sleep"\n' >"$tmp/host/sleep"
}
cat >"$tmp/host/docker" <<'FAKE'
#!/bin/bash
pull() { flaky pull && : >"$S/image"; }
running() {
	[ "$FAIL_STEP" != dies ] || { [ "$(cat "$S/n.poll" 2>/dev/null | wc -l)" -lt 3 ] && return 0 || return 1; }
	[ "$(cat "$S/status")" = 0 ]
}
cmd=$1
shift
case $cmd in
rm | cp) ;;
image) [ -e "$S/image" ] ;;
pull) pull ;;
run)
	[ -e "$S/image" ] || pull || exit 125
	script=${!#}
	script=${script//\/v\/bin/$S\/v\/bin}
	script=${script//touch \/ready/touch $S\/ready}
	script=${script//\/sbin\/init/init}
	rc=0
	if [ "$FAIL_STEP" = dies ]; then echo "fake: the container was killed" >"$S/log"; else PATH=$CTR:/usr/bin:/bin bash -c "$script" >"$S/log" 2>&1 || rc=$?; fi
	echo "$rc" >"$S/status" ;;
inspect)
	echo x >>"$S/n.poll"
	if running; then echo true; else echo false; fi ;;
logs) cat "$S/log" ;;
exec)
	shift
	running || { echo "Error response from daemon: container is not running" >&2; exit 1; }
	case "$*" in
	"test -f /ready") [ -e "$S/ready" ] ;;
	*ansible-galaxy*) [ -e "$S/ansible" ] && flaky galaxy ;;
	*ansible-playbook*) echo "ok=1 changed=0 unreachable=0 failed=0" ;;
	*" stat "* | stat*) printf '750 root:ahto /etc/ahto\n750 ahto:ahto /var/lib/ahto/lake\n' ;;
	*"systemctl show"*) echo no ;;
	esac ;;
*) echo "fake docker: unknown $cmd" >&2; exit 64 ;;
esac
FAKE
chmod +x "$tmp/ctr/"* "$tmp/host/docker" "$tmp/host/sleep"

calls() { cat "$tmp/state/n.$1" 2>/dev/null | wc -l | tr -d ' '; }
fail() { echo "FAIL: ansible-docker ($step x$times): $1: $out" >&2; exit 1; }
run_docker() { # run_docker <step> <times>
	step=$1 times=$2 rc=0
	local start=$SECONDS
	rm -rf "$tmp/state" && mkdir "$tmp/state"
	out=$(S=$tmp/state CTR=$tmp/ctr FAIL_STEP=$step FAIL_TIMES=$times PATH=$tmp/host:$tmp/ctr/:$base bash scripts/deploy-check.sh ansible-docker 2>&1) || rc=$?
	[ $((SECONDS - start)) -le 10 ] || fail "took over 10 s"
}
green() { # green <step> <times> : the check passes
	run_docker "$1" "$2"
	[ "$rc" = 0 ] || fail "exit $rc"
	case $out in *"check mode reports no change"*) ;; *) fail "did not finish" ;; esac
}
red() { # red <step> <text the output must carry> : always failing, three tries, then red
	run_docker "$1" 99
	[ "$rc" != 0 ] || fail "passed"
	case $out in *"$2"*) ;; *) fail "no '$2'" ;; esac
	[ "$(calls "$1")" = 3 ] || fail "$(calls "$1") tries, want 3"
}
green none 0
for s in pull update install pip galaxy; do green "$s" 1; done
red pull "E: fake pull failure"
red galaxy "E: fake galaxy failure"
for s in update install pip; do
	red "$s" "container did not come up; the end of its log:"
	case $out in *"E: fake $s failure"*) ;; *) fail "the log is not printed" ;; esac
	[ ! -e "$tmp/state/ready" ] || fail "/ready was written"
	[ "$(calls host-sleep)" = 0 ] || fail "waited for a stopped container"
done
run_docker dies 1
[ "$rc" != 0 ] || fail "passed"
case $out in *"fake: the container was killed"*) ;; *) fail "the log is not printed" ;; esac
[ "$(calls host-sleep)" = 2 ] || fail "$(calls host-sleep) waits, want 2: the loop did not stop with the container"
echo "deploy-check-test: ok (the guard refuses shims within 5 s and passes real binaries; the Cloudflare ranges check names each difference; the converge container's setup retries, fails with its log and is not waited for once stopped)"
