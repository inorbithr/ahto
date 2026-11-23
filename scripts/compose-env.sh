#!/bin/sh
# Makes .env from .env.example for compose.yaml, with a random password in every
# empty *_PASSWORD line. Does nothing when .env exists.
set -eu

cd "$(dirname "$0")/.."
[ -f .env ] && exit 0

umask 077
while IFS= read -r line; do
  case "$line" in
    *_PASSWORD=) printf '%s%s\n' "$line" "$(openssl rand -hex 24)" ;;
    *) printf '%s\n' "$line" ;;
  esac
done < .env.example > .env
echo "wrote .env with random passwords"
