#!/usr/bin/env bash
# Proves the container rule of the history store (atlas/rfc/0053): behind Docker, a caller on this
# machine is served and every other caller is refused. It needs Docker. It builds an image from this
# checkout, starts one container on a port of 127.0.0.1 with its own volume, asks, and removes the
# container, the volume and the image it made. Run it from the checkout's root.
set -euo pipefail

name=ahto-history-rule
image=ahto:history-rule
port=${PORT:-18188}
url=http://127.0.0.1:$port/v1/history/status
curl_image=curlimages/curl:latest
failed=0

cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker volume rm "$name" >/dev/null 2>&1 || true
  docker image rm "$image" >/dev/null 2>&1 || true
}
for kind in container volume; do
  if docker "$kind" inspect "$name" >/dev/null 2>&1; then
    echo "a $kind named $name exists already; remove it first" >&2
    exit 1
  fi
done
trap cleanup EXIT

# The address a published port arrives from. Ask the network, then see what a container sees.
peer=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
echo "bridge gateway: $peer"

docker build -q -f deploy/docker/Dockerfile --build-arg "AHTO_VERSION=$(scripts/version.sh)" -t "$image" . >/dev/null
docker run -d --name "$name" -p "127.0.0.1:$port:8080" -v "$name:/data" \
  -e AHTO_HISTORY_ENABLED=true -e "AHTO_HISTORY_CONTAINER_PEER=$peer" "$image" >/dev/null

for _ in $(seq 60); do
  curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1 && break
  sleep 1
done
token=$(docker exec "$name" ahto write-token)
ip=$(docker inspect "$name" -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}')

check() { # name want got
  if [ "$2" = "$3" ]; then echo "ok    $1: $3"; else
    echo "FAIL  $1: got $3, want $2"
    failed=1
  fi
}
code() { curl -s -o /dev/null -w '%{http_code}' --max-time 10 "$@" || true; }

check "the port is published on 127.0.0.1 only" "127.0.0.1:$port" "$(docker port "$name" 8080/tcp)"
check "this machine, with the write token" 200 "$(code -H "Ahto-Write: $token" "$url")"
check "this machine, without the token (sign-in off)" 403 "$(code "$url")"
check "this machine, another name in Host" 403 "$(code -H "Ahto-Write: $token" -H 'Host: ahto.example' "$url")"
check "this machine, through a proxy" 403 "$(code -H "Ahto-Write: $token" -H 'X-Forwarded-For: 203.0.113.9' "$url")"
check "another container, posing as this machine" 403 "$(docker run --rm "$curl_image" -s -o /dev/null -w '%{http_code}' --max-time 10 \
  -H "Ahto-Write: $token" -H "Host: 127.0.0.1:$port" "http://$ip:8080/v1/history/status" || true)"

if [ "$failed" -ne 0 ]; then
  echo "what the gateway's address list saw is the source of a published connection; compare:" >&2
  docker logs "$name" 2>&1 | tail -20 >&2
  exit 1
fi
echo "the container rule holds"
