#!/usr/bin/env bash
# demo-header-check.sh <origin> checks, from outside, that a public node's proxy decides the
# client address and keeps the session cookie Secure (atlas/study 0123, docs/identity.md "A public
# node"). The identity-on deploy step runs it against the node's public origin after the deploy.
#
#   scripts/demo-header-check.sh https://demo.example.org
#
# (a) Every Set-Cookie any probe answer carries has Secure and HttpOnly. A sign-in start sets no
#     cookie (the session cookie is set when a sign-in finishes, which needs an enrolled key), so
#     this is "no cookie without Secure"; the cookie's flags themselves are
#     src/protocol/publicsession_test.go's. COOKIE_REQUIRED=1 makes "no cookie seen" a failure.
# (b) One bucket: N probes without forged headers hit 429 after K answers. After SETTLE seconds
#     (the bucket refills) N probes that each carry a different forged CF-Connecting-IP, X-Real-IP
#     and X-Forwarded-For must hit 429 after K +/- SLACK answers too. If the proxy passed a forged
#     address on, each probe would get a fresh bucket and never be refused. An "answer" is the
#     probed route's success code (EXPECT, default 200), nothing else: a 4xx or 5xx that comes
#     before the limiter proves nothing, so a run whose responses are not EXPECT or 429 ends with
#     "nothing proven" and exit 2 instead of PASS or FAIL. Every run prints its status-code
#     histogram. A third run forges only CF-Connecting-IP, to name the header that changes the bucket.
#
# (c) The proxy ranges the Ansible role trusts are the ones Cloudflare publishes today
#     (`scripts/deploy-check.sh cloudflare-ranges`, #1822): a range missing there puts every visitor
#     who comes through it in one bucket. A difference fails; lists that cannot be read prove nothing.
#
# Only the gateway's own 429 counts. The gateway marks its refusal with its problem body: JSON
# {"code":"resource_exhausted","message":"too many requests from this client; try again in Ns"} (the
# request bucket, src/protocol/limit.go) or "too many sign-in starts; try again in N seconds" (the
# sign-in bucket, src/identity/service.go). It sets no header of its own (Retry-After is
# standard, an edge sends it too, so it proves nothing). A 429 without that body, such as an edge
# or CDN rule keyed on the real client address, would stop all runs at the same count whatever the
# proxy passed on, so it is "other": the run ends "nothing proven". The histograms show
# the split, "429 gateway xN, other xM".
#
# A run that ends "nothing proven" records its verdict and the script goes on with the next run,
# so one refused run does not hide the others. The exit code is the worst of all runs: 1 (fail)
# beats 2 (nothing proven), which beats 0 (pass). For the first answer of a run that is neither
# EXPECT nor 429 one "diag" line names the status, the Server header, cf-ray, cf-mitigated and the
# first 120 bytes of the body (control characters stripped), to say who refused. Set-Cookie
# values are never printed.
#
# The probe is a sign-in start (POST /api/v1/identity/signin/challenge): a public node with
# sign-in on bounds it per client (20 at once, then 1 a second), and every request is bound by
# protocol.limits.requests too. Set PROBE for another path, EXPECT for its success code (default
# 200), N (default 60), SETTLE (default 25 seconds, more than the bucket takes to refill), SLACK
# (default 2). MODE picks the runs: all (default, plain, forged and cf-only: up to N*3 requests),
# forged (plain and forged: up to N*2), cf (plain and cf-only: up to N*2) or plain (up to N). The
# plain run always runs, it gives K; MODE=plain proves nothing about (b) and exits 2. No secret
# and no write. Exit codes: 0 pass, 1 fail,
# 2 nothing proven. Run it against a node you own.
set -euo pipefail

origin=${1:?usage: scripts/demo-header-check.sh <origin, e.g. https://demo.example.org>}
origin=${origin%/}
probe=${PROBE:-/api/v1/identity/signin/challenge}
n=${N:-60}
settle=${SETTLE:-25}
slack=${SLACK:-2}
expect=${EXPECT:-200}
mode=${MODE:-all}
case "$mode" in all | plain | forged | cf) ;; *) echo "MODE must be all, plain, forged or cf, not '$mode'" >&2; exit 64 ;; esac
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# is_gateway_429 <body file> is true when the body is the gateway's own rate-limit problem answer.
# It leaves out "too many calls from this client" on purpose: that is the global call bucket
# (src/protocol/limit.go admitCall), one bucket for every client, so it stops plain and forged runs
# at the same count and would pass the check falsely. A global 429 counts as other: nothing proven.
is_gateway_429() {
  grep -Eq '^\{"code":"resource_exhausted","message":"too many (requests from this client|sign-in starts)(;|")' "$1"
}

# hval <name> prints the value of the first response header <name> of the last probe ("-" if none),
# control characters stripped. It never reads Set-Cookie.
hval() {
  local v
  v=$(grep -i -m1 "^$1:" "$tmp/h" | cut -d: -f2- | LC_ALL=C tr -d '[:cntrl:]' | sed 's/^ *//' || true)
  echo "${v:--}"
}

# diag <mode> <code> prints one line on stderr for an answer that is neither EXPECT nor 429.
diag() {
  echo "diag $1: first unexpected answer: status $2, server=$(hval server), cf-ray=$(hval cf-ray), cf-mitigated=$(hval cf-mitigated), body=\"$(head -c 120 "$tmp/body" | LC_ALL=C tr -d '[:cntrl:]')\"" >&2
}

# probe_run <mode> (plain, forged or cf) stops at the first 429 or after N probes. It writes one
# status code per line to $tmp/codes.<mode>, prints how many of them were EXPECT (the answers)
# and appends every Set-Cookie line to $tmp/cookies. A 429 also adds "gateway" or "other" to
# $tmp/429.<mode> by its body (is_gateway_429).
probe_run() {
  local mode=$1 i code ok=0 hdr args shown=0
  : >"$tmp/codes.$mode"
  : >"$tmp/429.$mode"
  for ((i = 1; i <= n; i++)); do
    args=(-sS -o "$tmp/body" -D "$tmp/h" -w '%{http_code}' -X POST -H 'Content-Type: application/json' --data '{}' --max-time 10)
    case "$mode" in
      forged) args+=(-H "CF-Connecting-IP: 198.51.100.$((i % 250 + 1))" -H "X-Real-IP: 203.0.113.$((i % 250 + 1))" -H "X-Forwarded-For: 192.0.2.$((i % 250 + 1))") ;;
      cf) args+=(-H "CF-Connecting-IP: 198.51.100.$((i % 250 + 1))") ;;
    esac
    : >"$tmp/body"; : >"$tmp/h" # a failed connect leaves curl's old body: never show a stale one
    code=$(curl "${args[@]}" "$origin$probe")
    echo "$code" >>"$tmp/codes.$mode"
    hdr=$(grep -i '^set-cookie:' "$tmp/h" || true)
    [ -z "$hdr" ] || printf '%s\n' "$hdr" >>"$tmp/cookies"
    if [ "$code" = 429 ]; then
      if is_gateway_429 "$tmp/body"; then echo gateway >>"$tmp/429.$mode"; else echo other >>"$tmp/429.$mode"; fi
      break
    fi
    if [ "$code" = "$expect" ]; then
      ok=$((ok + 1))
    elif [ "$shown" = 0 ]; then
      shown=1
      diag "$mode" "$code"
    fi
  done
  echo "$ok"
}

# histogram <mode> prints the status codes of a run as "code xcount" on one line, then how many
# of its 429s were the gateway's own and how many were not.
histogram() {
  local g o
  g=$(grep -c '^gateway$' "$tmp/429.$1" || true)
  o=$(grep -c '^other$' "$tmp/429.$1" || true)
  sort "$tmp/codes.$1" | uniq -c | awk '{printf "%s%s x%s", sep, $2, $1; sep = ", "} END {print ""}' | tr -d '\n'
  echo "; 429 gateway x$g, other x$o"
}

# other <mode> prints how many responses were neither EXPECT nor the gateway's own 429.
other() {
  local n m
  n=$(grep -vxE "$expect|429" "$tmp/codes.$1" | grep -c . || true)
  m=$(grep -c '^other$' "$tmp/429.$1" || true)
  echo $((n + m))
}

# rc is the worst verdict so far: 1 (fail) beats 2 (nothing proven) beats 0 (pass).
rc=0
worse() { if [ "$1" = 1 ] || [ "$rc" = 0 ]; then rc=$1; fi; }
nothing_proven() {
  echo "NOTHING PROVEN (b): $1; this is neither a pass nor a fail, check the route, EXPECT, a 429 from an edge in front of the gateway and the headers the edge drops" >&2
  worse 2
}
# usable <mode> <answers> is true when the run proves something: only EXPECT or the gateway's own 429, and an answer.
usable() { [ "$(other "$1")" -eq 0 ] && [ "$2" -gt 0 ]; }
absdiff() { echo $(($1 > $2 ? $1 - $2 : $2 - $1)); }

: >"$tmp/cookies"
forged=- cf=-
plain=$(probe_run plain)
echo "plain:  $plain answers ($expect) before the first 429 (of $n); statuses: $(histogram plain)"
plain_ok=1
if ! usable plain "$plain"; then
  plain_ok=0
  nothing_proven "the plain run got statuses other than $expect or the gateway's own 429, or no $expect answer at all"
fi
if [ "$plain_ok" = 1 ] && [ "$plain" -ge "$n" ]; then
  echo "FAIL: no 429 in $n probes without forged headers; raise N or PROBE a limited route, nothing was proven" >&2
  exit 1
fi
forged_ok=0 cf_ok=0
if [ "$mode" = all ] || [ "$mode" = forged ]; then
  echo "waiting ${settle}s for the bucket to refill"
  sleep "$settle"
  forged=$(probe_run forged)
  echo "forged: $forged answers ($expect) before the first 429 (of $n), each with its own CF-Connecting-IP, X-Real-IP and X-Forwarded-For; statuses: $(histogram forged)"
  if usable forged "$forged"; then
    forged_ok=1
  else
    nothing_proven "the forged run got statuses other than $expect or the gateway's own 429, or no $expect answer at all, so its answer count says nothing about the bucket"
  fi
fi
if [ "$mode" = all ] || [ "$mode" = cf ]; then
  echo "waiting ${settle}s for the bucket to refill"
  sleep "$settle"
  cf=$(probe_run cf)
  echo "cf-only: $cf answers ($expect) before the first 429 (of $n), each with its own CF-Connecting-IP only; statuses: $(histogram cf)"
  if usable cf "$cf"; then
    cf_ok=1
  else
    nothing_proven "the CF-Connecting-IP-only run got statuses other than $expect or the gateway's own 429, or no $expect answer at all"
  fi
fi
if [ "$mode" = plain ]; then
  echo "note (b, MODE=plain): only the baseline ran, nothing proven about (b)" >&2
  worse 2
fi
if [ "$plain_ok" = 1 ]; then
  if [ "$forged_ok" = 1 ] && [ "$(absdiff "$forged" "$plain")" -gt "$slack" ]; then
    echo "FAIL (b): forged client headers changed the bucket ($plain vs $forged answers): the proxy passes a client-sent address on" >&2
    if [ "$cf_ok" = 0 ]; then
      echo "  the CF-Connecting-IP-only run proved nothing or did not run" >&2
    elif [ "$(absdiff "$cf" "$plain")" -gt "$slack" ]; then
      echo "  CF-Connecting-IP alone changes the bucket ($plain vs $cf answers)" >&2
    else
      echo "  CF-Connecting-IP alone does not ($plain vs $cf answers): X-Real-IP or X-Forwarded-For is the one the proxy trusts" >&2
    fi
    worse 1
  elif [ "$cf_ok" = 1 ] && [ "$(absdiff "$cf" "$plain")" -gt "$slack" ]; then
    echo "FAIL (b): CF-Connecting-IP alone changed the bucket ($plain vs $cf answers)" >&2
    worse 1
  elif [ "$mode" = all ] && [ "$forged_ok" = 1 ] && [ "$cf_ok" = 1 ]; then
    echo "ok (b): one bucket, forged headers get no fresh budget"
  elif [ "$mode" = forged ] && [ "$forged_ok" = 1 ]; then
    echo "ok (b, MODE=forged): one bucket, forged headers get no fresh budget"
  elif [ "$mode" = cf ] && [ "$cf_ok" = 1 ]; then
    echo "ok (b, MODE=cf): one bucket, CF-Connecting-IP alone gets no fresh budget"
  fi
fi

if [ -s "$tmp/cookies" ]; then
  # A cookie answer must carry Secure and HttpOnly.
  if grep -vi 'secure' "$tmp/cookies" | grep -q . || grep -vi 'httponly' "$tmp/cookies" | grep -q .; then
    echo "FAIL (a): a Set-Cookie without Secure or HttpOnly was answered" >&2
    worse 1
  else
    echo "ok (a): every Set-Cookie carries Secure and HttpOnly"
  fi
elif [ "${COOKIE_REQUIRED:-}" = 1 ]; then
  echo "FAIL (a): no Set-Cookie was answered and COOKIE_REQUIRED=1" >&2
  worse 1
else
  echo "note (a): no Set-Cookie was answered (a sign-in start sets none); the cookie's flags were not exercised from outside"
fi
# (c) The role's list, compared here because this runs right after the deploy that used it.
ranges=0
"$(dirname "$0")/deploy-check.sh" cloudflare-ranges || ranges=$?
case "$ranges" in
  0) ;;
  1) echo "FAIL (c): the role's Cloudflare ranges are out of date" >&2; worse 1 ;;
  *) echo "NOTHING PROVEN (c): the Cloudflare ranges could not be compared" >&2; worse 2 ;;
esac
exit "$rc"
