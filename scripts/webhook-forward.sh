#!/usr/bin/env bash
# Sync a GitHub repository into the local lake as soon as it changes (RFC 0029).
#
#   scripts/webhook-forward.sh [OWNER/REPO]
#
# GitHub cannot reach 127.0.0.1, so this forwards the repository's push, create and release
# events to the local gateway with `gh webhook forward` (the cli/gh-webhook extension). It:
#   1. makes the secret file once (AHTO_WEBHOOK_SECRET_FILE, else ~/.config/ahto/webhook.secret),
#   2. points lake.webhook.secret_file at it in the saved settings, through the running
#      gateway when there is one, else in the settings file itself,
#   3. installs the extension when it is missing,
#   4. forwards until you stop it with Ctrl-C.
# OWNER/REPO defaults to the repository of the current folder. AHTO_URL is the gateway
# (default http://127.0.0.1:8080). Needs admin rights on the repository. Folders on this
# machine need none of this: the gateway watches them every 2 seconds.
set -euo pipefail

url=${AHTO_URL:-http://127.0.0.1:8080}
url=${url%/}
cfg=${XDG_CONFIG_HOME:-$HOME/.config}/ahto
secret=${AHTO_WEBHOOK_SECRET_FILE:-$cfg/webhook.secret}
saved=${AHTO_SETTINGS_FILE:-$cfg/settings.yaml}
repo=${1:-$(gh repo view --json nameWithOwner --jq .nameWithOwner)}

say() { printf '[webhook] %s\n' "$*"; }

# 1. The secret: random, readable by its owner only, made once and kept.
if [ ! -s "$secret" ]; then
  mkdir -p "$(dirname "$secret")"
  (umask 077 && openssl rand -hex 32 >"$secret")
  say "made $secret"
fi

# 2. lake.webhook.secret_file. A running gateway saves it (POST /v1/settings); the hook
# route turns on at its next start, as every setting but the log ones does.
up=0
curl -fsS -o /dev/null "$url/healthz" 2>/dev/null && up=1
if [ "$up" = 1 ]; then
  body=$(printf '{"values":{"lake.webhook.secret_file":"%s"}}' "$secret")
  if ! out=$(curl -fsS -X POST -H 'Content-Type: application/json' -d "$body" "$url/v1/settings" 2>&1); then
    say "the gateway did not save lake.webhook.secret_file: $out"
    say "set it yourself (config file or AHTO_LAKE_WEBHOOK_SECRET_FILE=$secret) and run this again"
    exit 1
  fi
elif [ ! -e "$saved" ]; then
  mkdir -p "$(dirname "$saved")"
  (umask 077 && printf 'lake:\n  webhook:\n    secret_file: %s\n' "$secret" >"$saved")
  say "wrote lake.webhook.secret_file to $saved"
elif ! grep -q 'secret_file:' "$saved"; then
  if grep -q '^lake:' "$saved"; then
    say "$saved already has a lake: section; add this under it and run again:"
    printf '  webhook:\n    secret_file: %s\n' "$secret"
    exit 1
  fi
  printf 'lake:\n  webhook:\n    secret_file: %s\n' "$secret" >>"$saved"
  say "added lake.webhook.secret_file to $saved"
fi

# The route answers 401 to a delivery with no signature once it is on, and 404 before.
if [ "$up" = 1 ]; then
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$url/hooks/v1/github")
  if [ "$code" = 404 ]; then
    say "the gateway at $url has no webhook yet: restart \`ahto serve\` so it reads the secret"
  else
    say "the gateway at $url takes webhooks"
  fi
else
  say "no gateway at $url yet: start \`ahto serve\`; events are forwarded once it answers"
fi

# 3 and 4. Forward until Ctrl-C. The extension only takes the secret as a flag.
gh extension list 2>/dev/null | grep -q 'cli/gh-webhook' || gh extension install cli/gh-webhook
say "forwarding push, create and release of $repo to $url/hooks/v1/github (Ctrl-C stops)"
exec gh webhook forward --repo="$repo" --events=push,create,release \
  --url="$url/hooks/v1/github" --secret="$(cat "$secret")"
