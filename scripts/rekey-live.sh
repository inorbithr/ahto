#!/usr/bin/env bash
# rekey-live.sh runs a guardian-quorum CA rekey (RFC 0014, issue 441) across three real ahto
# gateways on loopback that form one authority group, and checks on every node that the CA in
# force changed at the same entry, old sessions are refused, old admin keys are fenced, a
# redelegated admin writes again and the other nodes see it, and a follower that was down
# during the rekey catches up to the same CA.
#
#   scripts/rekey-live.sh     AHTO=<binary> to use a built binary (default dist/ahto)
#
# Opt-in: no default gate runs it (mise run rekey:live). It binds 127.0.0.1 only: HTTP on
# REKEY_PORT.. (default 18327, three ports) and p2p on REKEY_P2P.. (default 18337, three
# ports). Every node has its own HOME and XDG dirs under a fresh work dir (a temp dir, or
# the new or empty REKEY_WORK), and the script never touches another gateway.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
ahto=${AHTO:-$root/dist/ahto}
http=${REKEY_PORT:-18327}
p2pp=${REKEY_P2P:-18337}
# The work dir is a fresh temp dir, removed on exit; REKEY_KEEP=1 keeps it (and the nodes).
# REKEY_WORK names a dir of your own instead: it must be new or empty, and is never removed.
own=0 # 1 when this script made the work dir, the only one it may remove
if [[ -n ${REKEY_WORK:-} ]]; then
  if [[ -e $REKEY_WORK && ( ! -d $REKEY_WORK || -n $(ls -A "$REKEY_WORK") ) ]]; then
    printf 'FAIL: REKEY_WORK=%s must be a new or empty directory\n' "$REKEY_WORK" >&2
    exit 1
  fi
  mkdir -p "$REKEY_WORK"
  work=$(cd "$REKEY_WORK" && pwd)
else
  work=$(mktemp -d "${TMPDIR:-/tmp}/rekey-live.XXXXXX")
  own=1
fi

say() { printf '%s\n' "$*"; }
step() { printf '\n== %s\n' "$*"; }
fail() {
  printf 'FAIL: %s\n' "$*" >&2
  [[ ${REKEY_KEEP:-} == 1 ]] && printf 'the work dir is kept: %s\n' "$work" >&2
  exit 1
}
expect() { # expect <what> <text> <pattern>
  if ! grep -Eq -- "$3" <<<"$2"; then printf '%s\n' "$2" >&2; fail "$1: no match for /$3/"; fi
  say "ok   $1"
}
expect_not() {
  if grep -Eq -- "$3" <<<"$2"; then printf '%s\n' "$2" >&2; fail "$1: matched /$3/"; fi
  say "ok   $1"
}

# wait_for <what> <pattern> cmd...: run cmd until its output matches, for up to 30 seconds.
wait_for() {
  local what=$1 pat=$2 out=; shift 2
  for _ in $(seq 60); do
    out=$("$@" 2>&1 || true)
    if grep -Eq -- "$pat" <<<"$out"; then say "ok   $what"; return 0; fi
    sleep 0.5
  done
  printf '%s\n' "$out" >&2; fail "$what: no match for /$pat/"
}

idx() { echo $(( $(printf '%d' "'$1") - 97 )); }
port() { echo $((http + $(idx "$1"))); }
p2pport() { echo $((p2pp + $(idx "$1"))); }
dir() { echo "$work/$1"; }
# ax <node> args: run ahto as that node, with its own config and dirs.
ax() {
  local n=$1; shift
  HOME=$(dir "$n")/home XDG_DATA_HOME=$(dir "$n")/data XDG_CONFIG_HOME=$(dir "$n")/config \
    XDG_STATE_HOME=$(dir "$n")/state XDG_CACHE_HOME=$(dir "$n")/cache \
    "$ahto" --log-level error --config "$(dir "$n")/ahto.yaml" "$@"
}
# px <node> args: a p2p command with the node's gateway address.
curlx() { curl -sS -m 10 "$@"; }

# build the helper that signs a sign-in challenge of any node with node a's key: only a's key
# is a credential in the log (the founder), and `ahto ui` signs for its own gateway only.
signer=$work/rekey-live-sign
(cd "$root" && go build -o "$signer" ./scripts/rekey-live)
# session <node>: an admin session secret on that node, signed in with node a's key.
session() {
  "$signer" "$(dir a)/p2p/rk.key" "http://127.0.0.1:$(port "$1")" "$(dir "$1")/p2p/rk.key" 2>/dev/null || true
}
# api <node> <session> <path>: GET a gateway path as that session; prints the HTTP status last.
api() { curlx -w '\n%{http_code}' -H "ahto-session: $2" "http://127.0.0.1:$(port "$1")$3"; }

pids=()
cleanup() {
  [[ ${REKEY_KEEP:-} == 1 ]] && return 0 # a debugging aid: leave the nodes and the work dir
  for p in "${pids[@]:-}"; do [[ -n $p ]] && kill "$p" 2>/dev/null || true; done
  for p in "${pids[@]:-}"; do [[ -n $p ]] && wait "$p" 2>/dev/null || true; done
  [[ $own -eq 1 ]] && rm -rf "$work"
  return 0
}
trap cleanup EXIT

config() { # config <node> <extra network yaml>
  local n=$1
  mkdir -p "$(dir "$n")"/{home,data,config,state,cache,p2p}
  cat >"$(dir "$n")/ahto.yaml" <<YAML
lake:
  dir: $(dir "$n")/lake
protocol:
  listen: 127.0.0.1:$(port "$n")
p2p:
  enabled: true
  dir: $(dir "$n")/p2p
  nat: {port_map: false, autonat: false, hole_punching: false}
  dht: false
  listen: ["/ip4/127.0.0.1/tcp/$(p2pport "$n")"]
  networks:
    - id: rk
$2
YAML
}

start() { # start <node>: the gateway in the background, its pid in $work/<node>.pid
  local n=$1
  ax "$n" serve --no-ui --otlp-listen off >"$(dir "$n")/serve.log" 2>&1 &
  echo $! >"$(dir "$n")/pid"
  pids+=("$!")
  for _ in $(seq 60); do
    curlx -o /dev/null "http://127.0.0.1:$(port "$n")/healthz" 2>/dev/null && return 0
    sleep 0.5
  done
  tail -20 "$(dir "$n")/serve.log" >&2
  fail "node $n did not come up"
}
stop() { # stop <node>
  local p; p=$(cat "$(dir "$1")/pid")
  kill "$p"; wait "$p" 2>/dev/null || true
}

# ---- setup: three nodes, one network, one authority group ----
step "keys and the CA"
for n in a b c; do config "$n" ""; done
declare -A peer
for n in a b c; do
  peer[$n]=$(ax "$n" p2p init --network rk | sed -n 's/^peer id: //p')
  say "node $n peer id ${peer[$n]}"
done
# The CA is made on node a with no authority yet, so the v1 log can admit b and c; the
# founding log then carries them as workloads.
ca=$(ax a p2p ca init --network rk | sed -n 's/^ca: //p')
say "ca $ca"
for n in b c; do ax a p2p admit "${peer[$n]}" --name "node-$n" --role member >/dev/null; done
voters="[\"${peer[a]}\",\"${peer[b]}\",\"${peer[c]}\"]"
boot="/ip4/127.0.0.1/tcp/$(p2pport a)/p2p/${peer[a]}"
config a "      ca: $ca
      authority: {member: true, voters: $voters}"
for n in b c; do
  config "$n" "      ca: $ca
      bootstrap: [\"$boot\"]
      authority: {member: true, voters: $voters}"
done
ax a p2p ca init --network rk >/dev/null
for n in b c; do cp "$(dir a)/p2p/rk.members" "$(dir "$n")/p2p/rk.members"; done

step "start the three nodes"
for n in a b c; do start "$n"; done
has_session() { [[ -n $(session "$1") ]] && echo yes; }
for n in a b c; do wait_for "node $n signs in" '^yes$' has_session "$n"; done

step "guardians: 3 of 4"
# The guardians are keys on their own, each with its own config; their calls name node a's
# gateway with --listen. A guardian's step is a signed entry, so it needs no session.
for g in g1 g2 g3; do
  config "$g" ""
  peer[$g]=$(ax "$g" p2p init --network rk | sed -n 's/^peer id: //p')
  say "guardian $g ${peer[$g]}"
done
out=$(ax a p2p guardian set "${peer[a]}=a" "${peer[g1]}=g1" "${peer[g2]}=g2" "${peer[g3]}=g3" --k 3)
say "$out"
id=$(sed -n 's/^request: //p' <<<"$out")
ax a p2p guardian sign "$id" >/dev/null
# Each new guardian signs the change with its own key; the payload is read over a's gateway,
# the signature is made with no gateway and handed in through a.
sess=$(session a)
[[ -n $sess ]] || fail "no session on node a"
payload=$(api a "$sess" /v1/identity/guardians | sed '$d' |
  jq -r --arg id "$id" '(.openRequests // .open_requests)[] | select(.id==$id) | .payload' | base64 -d | xxd -p -c0)
for g in g1 g2 g3; do
  sig=$(ax "$g" p2p guardian sign "$id" --payload "$payload" --print 2>/dev/null)
  ax a p2p guardian sign "$id" --signature "$sig" --key "${peer[$g]}" >/dev/null
done
wait_for "four guardians, three needed" 'threshold: 3 of 4' ax a p2p guardian list

# post <node> <session> <path> <json>: POST as a session, or with no session when it is "".
post() {
  local h=(); [[ -n $2 ]] && h=(-H "ahto-session: $2")
  curlx -w '\n%{http_code}' -H 'Content-Type: application/json' "${h[@]}" -d "$4" "http://127.0.0.1:$(port "$1")$3"
}
# state <node> <session>: "ca=<key> at=<entry> entries=<n>" from the node's own log.
state() {
  post "$1" "$2" /v1/identity/ca/rekey '{}' | sed '$d' | jq -r '"ca=\(.ca) at=\(.rekey_at // "0") entries=\(.entries)"'
}

step "before the rekey: a session on every node"
declare -A sess
for n in a b c; do
  sess[$n]=$(session "$n")
  [[ -n ${sess[$n]} ]] || fail "no session on node $n"
  expect "node $n: the old session works" "$(api "$n" "${sess[$n]}" /v1/identity/guardians | tail -1)" '^200$'
  say "node $n before: $(state "$n" "${sess[$n]}")"
done

# ---- the rekey ----
# invite <node> <session>: an admin write, a member invite in the log; prints the status.
invite() { post "$1" "$2" /v1/identity/invites '{"role":"ROLE_MEMBER"}' | tail -1; }
# invites <node> <session>: how many invites that node's log holds.
invites() { api "$1" "$2" /v1/identity/invites | sed '$d' | jq -r '.total_size // 0'; }

step "before: an admin write on node a shows on b and c"
expect "node a writes an invite" "$(invite a "${sess[a]}")" '^200$'
for n in b c; do
  wait_for "node $n holds 1 invite" '^1$' invites "$n" "${sess[$n]}"
done
old_ca=$(state a "${sess[a]}" | sed -n 's/^ca=\([^ ]*\) .*/\1/p')

step "open the rekey on node a, minimum reader 4"
newkey=$work/new-ca.key
a_url=127.0.0.1:$(port a)
out=$(ax a p2p ca rekey --network rk --new-key "$newkey")
say "$out"
expect "the rekey is open" "$out" 'rekey request'
step "guardians g1, g2 and g3 sign, with no session"
for g in g1 g2 g3; do
  ax "$g" p2p ca rekey --network rk --listen "$a_url" --guardian-key "$(dir "$g")/p2p/rk.key" >/dev/null
done
wait_for "three of four signed" '3 of 3 guardians signed|3 of 4 guardians signed' ax a p2p ca rekey --network rk

step "node c is killed while the rekey is open"
stop c
say "node c stopped"

step "the new key proves itself"
ax a p2p ca rekey --network rk --new-key "$newkey" --prove >/dev/null
out=$(ax a p2p ca rekey --network rk)
say "$out"
expect_not "the rekey is no longer open" "$out" 'rekey request'

step "every node: the old sessions are refused"
for n in a b; do
  expect "node $n refuses the old session" "$(api "$n" "${sess[$n]}" /v1/identity/guardians | tail -1)" '^401$'
done

step "every node: the old admin key is fenced"
# a's node key was the admin the old CA delegated, so it signs in on every node. Only node a
# leads the log, so its write reaches the log and is refused there (a 400 that says so). A
# follower cannot lead, so the same write is a 503 that says so, and nothing is written.
fenced_on() { # fenced_on <node>
  local n=$1 fresh res code msg want words
  fresh=$(session "$n"); [[ -n $fresh ]] || fail "the old admin key did not sign in on node $n"
  res=$(post "$n" "$fresh" /v1/identity/invites '{"role":"ROLE_MEMBER"}')
  code=$(tail -1 <<<"$res"); msg=$(sed '$d' <<<"$res" | jq -r .message 2>/dev/null)
  say "node $n, the old admin key: $code $msg"
  if [[ $n == a ]]; then want=400 words='refused the entry'; else want=503 words='may not lead it'; fi
  expect "node $n: the write is a $want" "$code" "^$want\$"
  expect "node $n: the message says why" "$msg" "$words"
}
# node c is down at this point by design (it catches up later), so only a and b are asked.
for n in a b; do fenced_on "$n"; done

step "the new key delegates the admin key again, and the admin writes"
ax a p2p ca rekey --network rk --new-key "$newkey" --redelegate >/dev/null
declare -A now
for n in a b; do
  now[$n]=$(session "$n"); [[ -n ${now[$n]} ]] || fail "no new session on node $n"
done
expect "node a writes an invite again" "$(invite a "${now[a]}")" '^200$'
wait_for "node b holds 2 invites" '^2$' invites b "${now[b]}"
expect "the fenced write left nothing" "$(invites a "${now[a]}")" '^2$'

step "an entry dated past the wall-clock bound is refused on every node"
ca_new=$(state a "${now[a]}" | sed -n 's/^ca=\([^ ]*\) .*/\1/p')
draft=$(post a "${now[a]}" /v1/identity/ca/rekey "{\"delegate\":\"$ca_new\",\"signer\":\"$ca_new\",\"draft\":true}" | sed '$d' | jq -r .draft)
[[ -n $draft && $draft != null ]] || fail "no draft from node a"
late=$("$signer" future "$newkey" rk "$draft")
late_on() { # late_on <node>: the late entry is refused and the node's log is as it was
  local n=$1 before res
  before=$(state "$n" "${now[$n]}")
  res=$(post "$n" "${now[$n]}" /v1/identity/ca/rekey "{\"signed\":\"$late\"}")
  say "node $n: $(tail -1 <<<"$res") $(sed '$d' <<<"$res" | jq -r .message 2>/dev/null)"
  expect "node $n refuses the late entry with a 400" "$(tail -1 <<<"$res")" '^400$'
  expect "node $n says the entry is past now" "$(sed '$d' <<<"$res" | jq -r .message 2>/dev/null)" 'past now'
  [[ $(state "$n" "${now[$n]}") == "$before" ]] || fail "node $n: the log changed"
  say "ok   node $n log unchanged: $before"
}
for n in a b; do late_on "$n"; done

step "node c restarts and catches up"
start c
now[c]=
wait_for "node c signs in" '^yes$' has_session c
now[c]=$(session c)
expect "node c holds the same 2 invites" "$(invites c "${now[c]}")" '^2$'
late_on c
expect "node c refuses the old session" "$(api c "${sess[c]}" /v1/identity/guardians | tail -1)" '^401$'

step "every node reports the same new CA at the same entry"
want=
for n in a b c; do
  s=$(state "$n" "${now[$n]}"); say "node $n after: $s"
  [[ -z $want ]] && want=$s
  [[ $s == "$want" ]] || fail "node $n differs from node a"
  say "ok   node $n matches node a"
done
[[ $want != "ca=$old_ca "* ]] || fail "the CA did not change"
say "ok   the CA changed"
expect_not "the rekey is on the log" "$want" ' at=0 '

step "stop every node, and show none is left"
for n in a b c; do stop "$n"; done
left=$(lsof -nP -iTCP:"$http-$((http + 3))" -iTCP:"$p2pp-$((p2pp + 3))" 2>/dev/null | grep -c . || true)
say "listeners on the test ports: $left"
[[ $left -eq 0 ]] || fail "something is still running"
if [[ ${REKEY_KEEP:-} != 1 && $own -eq 1 ]]; then
  rm -rf "$work"
  [[ ! -e $work ]] || fail "the work dir is still there"
  say "the work dir is gone"
fi
say "PASS: guardian-quorum rekey on three nodes"
