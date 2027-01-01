#!/usr/bin/env bash
# tester-live.sh runs the tester path of docs/identity.md ("Give a tester a key", with `ahto identity join` and `login`) against one real,
# scratch, PUBLIC gateway with sign-in on: an admin makes a tester invite, a new device key redeems it
# over REST with the ahto binary alone, and the tester's session makes REST and MCP calls at the tester rate while a visitor from
# the same address is limited at the client rate. It never touches another gateway.
#
#   scripts/tester-live.sh     AHTO=<binary> to use a built one (default: built here, the full build)
#
# RELEASED="v0.2.12 newest" also lets these released programs, fetched with scripts/get.sh, sign in at the
# gateway with the commands an agent uses; a path is a program that is there already. The trial run of a
# release does so, as programs on other machines are updated later than a gateway.
#
# Opt-in (no default gate runs it). It binds 127.0.0.1 only: HTTP on TESTER_PORT (default 18417) and
# p2p on TESTER_P2P (default 18418). The node has its own HOME and XDG dirs under a fresh temp dir, which
# is removed on exit, and the gateway is killed and waited for in the same script.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
http=${TESTER_PORT:-18417}
p2pp=${TESTER_P2P:-18418}
work=$(mktemp -d "${TMPDIR:-/tmp}/tester-live.XXXXXX")
base=http://127.0.0.1:$http
visitor_ip=203.0.113.50 # a documentation address, sent as a proxy would

say() { printf '%s\n' "$*"; }
step() { printf '\n== %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
pid=
cleanup() {
  [[ -n $pid ]] && kill "$pid" 2>/dev/null || true
  [[ -n $pid ]] && wait "$pid" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

ahto=${AHTO:-$work/ahto}
helper=$work/rekey-live # the admin sign-in with the node key only; the tester uses `ahto identity`
if [[ -z ${AHTO:-} ]]; then
  step "build"
  (cd "$root" && CGO_ENABLED=1 go build -tags duckdb_arrow -trimpath -o "$ahto" ./entrypoint)
fi
(cd "$root" && go build -o "$helper" ./scripts/rekey-live)

ax() {
  HOME=$work/home XDG_DATA_HOME=$work/data XDG_CONFIG_HOME=$work/config XDG_STATE_HOME=$work/state XDG_CACHE_HOME=$work/cache \
    "$ahto" --log-level error --config "$work/ahto.yaml" "$@"
}
mkdir -p "$work"/{home,data,config,state,cache,p2p}
config() { # config <extra network yaml>
  cat >"$work/ahto.yaml" <<YAML
public: true
lake:
  dir: $work/lake
protocol:
  listen: 127.0.0.1:$http
  allow_remote: true
  limits:
    tester: {requests: {per_second: 200, burst: 2000}, calls: {per_second: 200, burst: 2000}}
p2p:
  enabled: true
  dir: $work/p2p
  nat: {port_map: false, autonat: false, hole_punching: false}
  dht: false
  listen: ["/ip4/127.0.0.1/tcp/$p2pp"]
  networks:
    - id: tl
$1
YAML
}

step "found a one-node network with sign-in on, in public mode, with the tester tier set"
config ""
peer=$(ax p2p init --network tl | sed -n 's/^peer id: //p')
ca=$(ax p2p ca init --network tl | sed -n 's/^ca: //p')
config "      ca: $ca
      authority: {member: true, voters: [\"$peer\"]}
      share: [{repo: \"*/*/*\", access: read}]"
ax p2p ca init --network tl >/dev/null
# The gateway is started directly, not through ax, so pid is the gateway's own and the trap stops it.
HOME=$work/home XDG_DATA_HOME=$work/data XDG_CONFIG_HOME=$work/config XDG_STATE_HOME=$work/state XDG_CACHE_HOME=$work/cache \
  "$ahto" --log-level error --config "$work/ahto.yaml" serve --no-ui --otlp-listen off >"$work/serve.log" 2>&1 &
pid=$!
for _ in $(seq 60); do curl -sS -m 5 -o /dev/null "$base/healthz" 2>/dev/null && break; sleep 0.5; done
admin=
for _ in $(seq 60); do
  admin=$("$helper" "$work/p2p/tl.key" "$base" "$work/p2p/tl.key" 2>/dev/null || true)
  [[ -n $admin ]] && break
  sleep 0.5
done
[[ -n $admin ]] || { tail -20 "$work/serve.log" >&2; fail "no admin session"; }
say "ok   the admin signed in"

step "admin: mint a tester invite, 30 days to use it and 30 days of access once redeemed"
inv=$(curl -sS -X POST "$base/v1/identity/invites" -H "ahto-session: $admin" -H 'content-type: application/json' \
  -d '{"role":"ROLE_MEMBER","ttl":"2592000s","access_ttl":"2592000s"}')
say "$inv" | sed 's/"token":"[^"]*"/"token":"<shown once>"/'
token=$(jq -r .token <<<"$inv")
[[ -n $token && $token != null ]] || fail "no invite token"

step "tester: redeem it with a new device key over REST and sign in"
sess=$(ax identity join --url "$base" --invite "$token" --key "$work/tester.key")
[[ -n $sess ]] || fail "no tester session"
say "ok   the tester has a session"
[[ $(stat -c %a "$work/tester.key" 2>/dev/null || stat -f %Lp "$work/tester.key") == 600 ]] || fail "the key file is not 0600"
[[ -s $work/tester.key.peer ]] || fail "no peer file beside the key"
ax identity join --url "$base" --invite "$token" --key "$work/tester.key" >/dev/null 2>&1 && fail "join overwrote the key file"
again=$(ax identity login --url "$base" --key "$work/tester.key")
[[ -n $again && $again != "$sess" ]] || fail "no second session from login"
say "ok   a second sign-in with the same key file gave a new session; a join over the key file was refused"
code=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$base/v1/identity/invites/accept" -H 'content-type: application/json' -d "{\"token\":\"$token\"}")
say "a second use of the invite answers $code (not 200)"
[[ $code != 200 ]] || fail "the invite worked twice"

# hits <session or ""> <n>: n REST reads (a ping, which a public gateway answers anyone) from the one address, the statuses counted.
hits() {
  local h=(-H "CF-Connecting-IP: $visitor_ip"); [[ -n $1 ]] && h+=(-H "ahto-session: $1")
  for _ in $(seq "$2"); do curl -sS -o /dev/null -w '%{http_code}\n' "${h[@]}" "$base/v1/base/ping?message=rest"; done | sort | uniq -c | tr '\n' ' '
}
step "REST: 500 reads from one address"
v=$(hits '' 500); say "visitor (no session):                       $v"
t=$(hits "$sess" 500); say "tester (session, same address, spent budget): $t"
grep -q ' 429 ' <<<"$v " || fail "the visitor was not limited"
grep -q ' 429 ' <<<"$t " && fail "the tester was limited"
say "ok   the visitor gets 429 past its burst of 200; the tester, counted by person at 200/s with a burst of 2000, does not"

step "MCP: a tool call with the tester's session"
mcp=$(curl -sS -H "CF-Connecting-IP: $visitor_ip" -H "ahto-session: $sess" -H 'content-type: application/json' -H 'accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"base_ping","arguments":{"message":"tester"}}}' "$base/mcp")
say "$mcp" | head -c 400; echo
grep -q 'tester' <<<"$mcp" || fail "the MCP call was not answered"

step "the tester cannot write"
w=$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "ahto-session: $sess" -H 'content-type: application/json' -d '{}' "$base/v1/identity/invites")
say "a tester's POST /v1/identity/invites answers $w"
[[ $w == 403 ]] || fail "a tester made an invite"

step "admin: revoke the tester; the next call is refused"
person=$(curl -sS -H "ahto-session: $sess" "$base/v1/identity/session" | jq -r .person.id)
curl -sS -o /dev/null -X POST "$base/v1/identity/revoke" -H "ahto-session: $admin" -H 'content-type: application/json' -d "{\"person_id\":\"$person\"}"
r=$(curl -sS -o /dev/null -w '%{http_code}' -H "ahto-session: $sess" "$base/v1/identity/session")
say "after the revoke the tester's session call answers $r; a read of the public gateway is a visitor's again"
[[ $r == 401 ]] || fail "a revoked tester was served"

# released <tag, newest or path>: that program joins, signs in and gets an agent's headers and tools, as a machine of its own.
released() {
  local own=$work/released-${1//\//_} bin=$1 token out err=$work/released.err
  mkdir -p "$own"
  if [[ ! -x $bin ]]; then
    local pick=(); [[ $1 == newest ]] || pick=(--version "$1")
    # The trial run sets AHTO_VERSION to the tag it builds. get.sh reads it too, and that release is not out yet.
    HOME=$own env -u AHTO_VERSION sh "$root/scripts/get.sh" "${pick[@]+"${pick[@]}"}" --bin-dir "$own/bin" --no-doctor >"$err" 2>&1 || { tail -5 "$err" >&2; fail "$1 was not fetched"; }
    bin=$own/bin/ahto
  fi
  old() { HOME=$own XDG_DATA_HOME=$own/data XDG_CONFIG_HOME=$own/config XDG_STATE_HOME=$own/state XDG_CACHE_HOME=$own/cache "$bin" "$@" 2>"$err"; }
  token=$(curl -sS -X POST "$base/v1/identity/invites" -H "ahto-session: $admin" -H 'content-type: application/json' \
    -d '{"role":"ROLE_MEMBER","ttl":"600s"}' | jq -r .token)
  old identity join --url "$base" --invite "$token" >/dev/null || { cat "$err" >&2; fail "$1: identity join"; }
  old identity login --url "$base" >/dev/null || { cat "$err" >&2; fail "$1: identity login"; }
  out=$(old mcp-headers --url "$base/mcp") || { cat "$err" >&2; fail "$1: mcp-headers"; }
  out=$(jq -r '.["ahto-session"] // .["Ahto-Session"]' <<<"$out")
  [[ $(curl -sS -o /dev/null -w '%{http_code}' -H "ahto-session: $out" "$base/v1/identity/session") == 200 ]] || fail "$1: the session of mcp-headers is not known"
  out=$(printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' | old mcp-proxy --url "$base/mcp")
  # A public gateway answers a visitor too: the proxy says on stderr when it could not sign in.
  if ! jq -e '.result.tools | length > 0' <<<"$out" >/dev/null || grep -q 'ahto mcp-proxy:' "$err"; then cat "$err" >&2; fail "$1: mcp-proxy"; fi
  say "ok   $("$bin" --version): join, login, mcp-headers and mcp-proxy"
}
if [[ -n ${RELEASED:-} ]]; then
  step "released programs sign in at this gateway"
  for one in $RELEASED; do released "$one"; done
fi
say; say "tester-live: all steps passed"
