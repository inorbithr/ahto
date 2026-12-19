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
# Only the gateway's own 429 counts. The gateway marks its refusal with its problem body: JSON
# {"code":"resource_exhausted","message":"too many requests from this client; try again in Ns"} (the
# request bucket, src/protocol/limit.go) or "too many sign-in starts; try again in N seconds" (the
# sign-in bucket, src/identity/service.go). It sets no header of its own (Retry-After is
# standard, an edge sends it too, so it proves nothing). A 429 without that body, such as an edge
# or CDN rule keyed on the real client address, would stop all runs at the same count whatever the
# proxy passed on, so it is "other": the run ends "nothing proven" (exit 2). The histograms show
# the split, "429 gateway xN, other xM".
#
# The probe is a sign-in start (POST /api/v1/identity/signin/challenge): a public node with
# sign-in on bounds it per client (20 at once, then 1 a second), and every request is bound by
# protocol.limits.requests too. Set PROBE for another path, EXPECT for its success code (default
# 200), N (default 60), SETTLE (default 25 seconds, more than the bucket takes to refill), SLACK
# (default 2). It sends up to N*3 requests, no secret and no write. Exit codes: 0 pass, 1 fail,
# 2 nothing proven. Run it against a node you own.
set -euo pipefail

origin=${1:?usage: scripts/demo-header-check.sh <origin, e.g. https://demo.example.org>}
origin=${origin%/}
probe=${PROBE:-/api/v1/identity/signin/challenge}
n=${N:-60}
settle=${SETTLE:-25}
slack=${SLACK:-2}
expect=${EXPECT:-200}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# is_gateway_429 <body file> is true when the body is the gateway's own rate-limit problem answer.
# It leaves out "too many calls from this client" on purpose: that is the global call bucket
# (src/protocol/limit.go admitCall), one bucket for every client, so it stops plain and forged runs
# at the same count and would pass the check falsely. A global 429 counts as other: nothing proven.
is_gateway_429() {
  grep -Eq '^\{"code":"resource_exhausted","message":"too many (requests from this client|sign-in starts)(;|")' "$1"
}

# probe_run <mode> (plain, forged or cf) stops at the first 429 or after N probes. It writes one
# status code per line to $tmp/codes.<mode>, prints how many of them were EXPECT (the answers)
# and appends every Set-Cookie line to $tmp/cookies. A 429 also adds "gateway" or "other" to
# $tmp/429.<mode> by its body (is_gateway_429).
probe_run() {
  local mode=$1 i code ok=0 hdr args
  : >"$tmp/codes.$mode"
  : >"$tmp/429.$mode"
  for ((i = 1; i <= n; i++)); do
    args=(-sS -o "$tmp/body" -D "$tmp/h" -w '%{http_code}' -X POST -H 'Content-Type: application/json' --data '{}' --max-time 10)
    case "$mode" in
      forged) args+=(-H "CF-Connecting-IP: 198.51.100.$((i % 250 + 1))" -H "X-Real-IP: 203.0.113.$((i % 250 + 1))" -H "X-Forwarded-For: 192.0.2.$((i % 250 + 1))") ;;
      cf) args+=(-H "CF-Connecting-IP: 198.51.100.$((i % 250 + 1))") ;;
    esac
    code=$(curl "${args[@]}" "$origin$probe")
    echo "$code" >>"$tmp/codes.$mode"
    hdr=$(grep -i '^set-cookie:' "$tmp/h" || true)
    [ -z "$hdr" ] || printf '%s\n' "$hdr" >>"$tmp/cookies"
    if [ "$code" = 429 ]; then
      if is_gateway_429 "$tmp/body"; then echo gateway >>"$tmp/429.$mode"; else echo other >>"$tmp/429.$mode"; fi
      break
    fi
    [ "$code" != "$expect" ] || ok=$((ok + 1))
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

nothing_proven() {
  echo "NOTHING PROVEN (b): $1; this is neither a pass nor a fail, check the route, EXPECT, a 429 from an edge in front of the gateway and the headers the edge drops" >&2
  exit 2
}

: >"$tmp/cookies"
fail=0
plain=$(probe_run plain)
echo "plain:  $plain answers ($expect) before the first 429 (of $n); statuses: $(histogram plain)"
if [ "$(other plain)" -gt 0 ] || [ "$plain" -eq 0 ]; then
  nothing_proven "the plain run got statuses other than $expect or the gateway's own 429, or no $expect answer at all"
fi
if [ "$plain" -ge "$n" ]; then
  echo "FAIL: no 429 in $n probes without forged headers; raise N or PROBE a limited route, nothing was proven" >&2
  exit 1
fi
echo "waiting ${settle}s for the bucket to refill"
sleep "$settle"
forged=$(probe_run forged)
echo "forged: $forged answers ($expect) before the first 429 (of $n), each with its own CF-Connecting-IP, X-Real-IP and X-Forwarded-For; statuses: $(histogram forged)"
if [ "$(other forged)" -gt 0 ] || [ "$forged" -eq 0 ]; then
  nothing_proven "the forged run got statuses other than $expect or the gateway's own 429, or no $expect answer at all, so its answer count says nothing about the bucket"
fi
echo "waiting ${settle}s for the bucket to refill"
sleep "$settle"
cf=$(probe_run cf)
echo "cf-only: $cf answers ($expect) before the first 429 (of $n), each with its own CF-Connecting-IP only; statuses: $(histogram cf)"
if [ "$(other cf)" -gt 0 ] || [ "$cf" -eq 0 ]; then
  nothing_proven "the CF-Connecting-IP-only run got statuses other than $expect or the gateway's own 429, or no $expect answer at all"
fi
absdiff() { echo $(($1 > $2 ? $1 - $2 : $2 - $1)); }
if [ "$(absdiff "$forged" "$plain")" -gt "$slack" ]; then
  echo "FAIL (b): forged client headers changed the bucket ($plain vs $forged answers): the proxy passes a client-sent address on" >&2
  if [ "$(absdiff "$cf" "$plain")" -gt "$slack" ]; then
    echo "  CF-Connecting-IP alone changes the bucket ($plain vs $cf answers)" >&2
  else
    echo "  CF-Connecting-IP alone does not ($plain vs $cf answers): X-Real-IP or X-Forwarded-For is the one the proxy trusts" >&2
  fi
  fail=1
elif [ "$(absdiff "$cf" "$plain")" -gt "$slack" ]; then
  echo "FAIL (b): CF-Connecting-IP alone changed the bucket ($plain vs $cf answers)" >&2
  fail=1
else
  echo "ok (b): one bucket, forged headers get no fresh budget"
fi

if [ -s "$tmp/cookies" ]; then
  # A cookie answer must carry Secure and HttpOnly.
  if grep -vi 'secure' "$tmp/cookies" | grep -q . || grep -vi 'httponly' "$tmp/cookies" | grep -q .; then
    echo "FAIL (a): a Set-Cookie without Secure or HttpOnly was answered" >&2
    fail=1
  else
    echo "ok (a): every Set-Cookie carries Secure and HttpOnly"
  fi
elif [ "${COOKIE_REQUIRED:-}" = 1 ]; then
  echo "FAIL (a): no Set-Cookie was answered and COOKIE_REQUIRED=1" >&2
  fail=1
else
  echo "note (a): no Set-Cookie was answered (a sign-in start sets none); the cookie's flags were not exercised from outside"
fi
exit "$fail"
