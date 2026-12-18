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
#     (the bucket refills) N probes that each carry a different forged CF-Connecting-IP and
#     X-Real-IP must hit 429 after K +/- SLACK answers too. If the proxy passed a forged address
#     on, each probe would get a fresh bucket and never be refused.
#
# The probe is a sign-in start (POST /api/v1/identity/signin/challenge): a public node with
# sign-in on bounds it per client (20 at once, then 1 a second), and every request is bound by
# protocol.limits.requests too. Set PROBE for another path, N (default 60), SETTLE (default 25
# seconds, more than the bucket takes to refill), SLACK (default 2). It sends N*2 requests, no
# secret and no write. Run it against a node you own.
set -euo pipefail

origin=${1:?usage: scripts/demo-header-check.sh <origin, e.g. https://demo.example.org>}
origin=${origin%/}
probe=${PROBE:-/api/v1/identity/signin/challenge}
n=${N:-60}
settle=${SETTLE:-25}
slack=${SLACK:-2}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# probe_run <mode> prints how many answers came before the first 429 (N when there was none)
# and appends every Set-Cookie line to $tmp/cookies.
probe_run() {
  local mode=$1 i code ok=0 hdr args
  for ((i = 1; i <= n; i++)); do
    args=(-sS -o /dev/null -D "$tmp/h" -w '%{http_code}' -X POST -H 'Content-Type: application/json' --data '{}' --max-time 10)
    if [ "$mode" = forged ]; then
      args+=(-H "CF-Connecting-IP: 198.51.100.$((i % 250 + 1))" -H "X-Real-IP: 203.0.113.$((i % 250 + 1))" -H "X-Forwarded-For: 192.0.2.$((i % 250 + 1))")
    fi
    code=$(curl "${args[@]}" "$origin$probe")
    hdr=$(grep -i '^set-cookie:' "$tmp/h" || true)
    [ -z "$hdr" ] || printf '%s\n' "$hdr" >>"$tmp/cookies"
    if [ "$code" = 429 ]; then
      echo "$ok"
      return 0
    fi
    ok=$((ok + 1))
  done
  echo "$ok"
}

: >"$tmp/cookies"
fail=0
plain=$(probe_run plain)
echo "plain:  $plain answers before the first 429 (of $n)"
if [ "$plain" -ge "$n" ]; then
  echo "FAIL: no 429 in $n probes without forged headers; raise N or PROBE a limited route, nothing was proven" >&2
  exit 1
fi
echo "waiting ${settle}s for the bucket to refill"
sleep "$settle"
forged=$(probe_run forged)
echo "forged: $forged answers before the first 429 (of $n), each with its own CF-Connecting-IP, X-Real-IP and X-Forwarded-For"
diff=$((forged > plain ? forged - plain : plain - forged))
if [ "$diff" -gt "$slack" ]; then
  echo "FAIL (b): forged client headers changed the bucket ($plain vs $forged answers): the proxy passes a client-sent address on" >&2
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
