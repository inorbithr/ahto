#!/usr/bin/env bash
# deploy-check.sh checks the DevOps helpers under deploy/ without touching any cloud or
# server: `scripts/deploy-check.sh terraform` runs fmt, init -backend=false, validate and
# tflint on every module, provider directory and example under deploy/terraform;
# `scripts/deploy-check.sh ansible` runs yamllint, ansible-lint and a syntax check on
# deploy/ansible. `scripts/deploy-check.sh ansible-docker` converges the role in one
# throwaway systemd container and checks /healthz through Caddy and a second run that changes
# nothing (needs docker and network; run by
# .github/workflows/ansible-converge.yml). `scripts/deploy-check.sh helm` lints the
# chart in deploy/helm/ahto and renders it with its defaults and every ci/*-values.yaml (no
# cluster). `scripts/deploy-check.sh helm-kind` installs the chart in a throwaway kind cluster
# with the image built from the latest release, queries /healthz, runs `helm test`, upgrades and
# uninstalls (AHTO_IMAGE=<local image> uses that image instead of the release's; AHTO_QUERY_SMOKE=1
# also enables queryService, queries it with a Flight SQL client and needs go, see query_check;
# needs docker and network; run by .github/workflows/helm-kind.yml, never on a
# developer Mac). `scripts/deploy-check.sh agent-path` walks a new agent's path against a gateway
# in a container (AHTO_IMAGE=<image>; see agent_path below; `mise run agent:path`).
# `scripts/deploy-check.sh claude-image` checks the binary of a claude image target
# (AHTO_IMAGE=<image>; see claude_image below; `mise run claude-image:check`).
# `scripts/deploy-check.sh ansible` first resolves uv, yamllint, ansible-lint, ansible-playbook
# and ansible-galaxy to real binaries outside the mise shims and stops at once if one is missing
# (ansible_guard, issue 1803). `scripts/deploy-check.sh cloudflare-ranges` compares the proxy ranges the
# role trusts with the lists Cloudflare publishes (see cloudflare_ranges below; `mise run deploy:cloudflare`;
# needs network, so it is not part of `ansible`). `mise run deploy:terraform`, `mise run deploy:ansible`, `mise run helm:check`
# and `mise run helm:kind` run them with the tools pinned in mise.toml. To add a helper, add its
# case below and a task in mise.toml (deploy/README.md).
set -euo pipefail
cd "$(dirname "$0")/.."

terraform_check() {
  command -v terraform >/dev/null || { echo "terraform is not installed (mise run deploy:terraform installs it)" >&2; exit 1; }
  terraform fmt -check -recursive deploy/terraform
  local dir
  # Every directory with a .tf file is a root or a module; each is validated on its own.
  while IFS= read -r dir; do
    echo "== $dir"
    terraform -chdir="$dir" init -backend=false -input=false >/dev/null
    terraform -chdir="$dir" validate
    if tflint --version >/dev/null 2>&1; then
      tflint --config="$PWD/deploy/terraform/.tflint.hcl" --chdir="$dir"
    else
      echo "tflint is not installed, skipped" >&2
    fi
  done < <(find deploy/terraform -name '*.tf' -not -path '*/.terraform/*' -exec dirname {} \; | sort -u)
}

# resolve_tool <name> prints the path of a real binary for <name> on PATH, skipping every mise
# shims directory (a directory named shims, $MISE_SHIMS_DIR, and anything whose link points at
# mise). A shim of a tool that is not installed runs `mise`, which runs the shim again: on
# 2026-12-17 `mise run deploy:ansible` with its pinned uv missing started processes until the
# per-user limit (issue 1803). Exit 1 and no output when there is none.
resolve_tool() {
  local d c IFS=:
  for d in $PATH; do
    [ -n "$d" ] || continue
    case $d in */shims | */shims/) continue ;; esac
    [ -z "${MISE_SHIMS_DIR:-}" ] || [ "${d%/}" != "${MISE_SHIMS_DIR%/}" ] || continue
    c=$d/$1
    [ -f "$c" ] && [ -x "$c" ] || continue
    case $(readlink "$c" 2>/dev/null || true) in */mise | mise) continue ;; esac
    printf '%s\n' "$c"
    return 0
  done
  return 1
}

# ansible_guard resolves every tool the check calls to a real binary before any is run, and
# drops the shims directories from PATH so a child (uv, pipx, ansible) cannot reach a shim either.
# A missing tool stops the check at once with its name. `scripts/deploy-check.sh ansible-guard`
# runs only this (scripts/deploy-check-test.sh).
ansible_guard() {
  local t d clean='' IFS
  for t in uv yamllint ansible-lint ansible-playbook ansible-galaxy; do
    resolve_tool "$t" >/dev/null || { echo "$t is not installed as a real binary outside the mise shims (mise run deploy:ansible installs it; it will not call a shim, which can recurse)" >&2; exit 1; }
  done
  IFS=:
  for d in $PATH; do
    case $d in */shims | */shims/) continue ;; esac
    [ -z "${MISE_SHIMS_DIR:-}" ] || [ "${d%/}" != "${MISE_SHIMS_DIR%/}" ] || continue
    clean=${clean:+$clean:}$d
  done
  export PATH=$clean
}

ansible_check() {
  ansible_guard
  # The collections the role calls, into a scratch directory (nothing is installed system-wide).
  local cols
  cols=$(mktemp -d)
  # shellcheck disable=SC2064
  trap "rm -rf '$cols'" EXIT
  export ANSIBLE_COLLECTIONS_PATH=$cols ANSIBLE_CONFIG=$PWD/deploy/ansible/ansible.cfg
  ansible-galaxy collection install --no-deps -r deploy/ansible/requirements.yml -p "$cols" >/dev/null
  yamllint -c deploy/ansible/.yamllint deploy/ansible
  (cd deploy/ansible && ansible-lint --offline -c .ansible-lint playbooks roles tests)
  ansible-playbook -i deploy/ansible/inventory.example.ini --syntax-check deploy/ansible/playbooks/ahto.yml
  # The rendered ahto.yaml has no p2p section by default and the relay's with the vars files.
  (cd deploy/ansible && ansible-playbook -i localhost, tests/render-p2p.yml)
  (cd deploy/ansible && ansible-playbook -i localhost, tests/relay-only.yml)
  # The identity-only run: first run makes the network, second changes nothing, empty shares fail, a failed health check restores both files.
  (cd deploy/ansible && ansible-playbook -i localhost, tests/identity-only.yml)
  # The first-admin invite: the token reaches a 0600 file and no log, the node key's session is ended.
  (cd deploy/ansible && ansible-playbook -i localhost, tests/identity-admin-invite.yml)
  # The tester link's block in an existing ahto.yaml: one protocol.limits, only its own lines, off removes only them.
  (cd deploy/ansible && ansible-playbook -i localhost, tests/tester-link-config.yml)
  # The rendered Caddyfile sets the client address itself (study 0123).
  (cd deploy/ansible && ansible-playbook -i localhost, tests/render-caddy.yml)
}

# The proxy ranges Caddy trusts (ahto_cloudflare_ranges in the role's defaults) against the two lists
# Cloudflare publishes (#1822, study 0123). A range missing here makes everyone who comes through it share
# one rate limit; a range Cloudflare gave up would still be believed. Prints every difference and exits 1;
# a list that cannot be read, is empty or holds anything but ranges proves nothing and exits 2, never 0.
# CF_RANGES_V4 and CF_RANGES_V6 name other lists (scripts/deploy-check-test.sh gives file:// ones).
cloudflare_ranges() (
  role=deploy/ansible/roles/ahto/defaults/main.yml
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  awk '/^ahto_cloudflare_ranges:/ {on = 1; next} on && /^[^ #]/ {exit} on && $1 == "-" {print $2}' "$role" | sort >"$tmp/ours"
  [ -s "$tmp/ours" ] || { echo "cloudflare-ranges: no ahto_cloudflare_ranges in $role" >&2; exit 2; }
  fetch() { # fetch <url> <what a range looks like>
    curl -fsS --retry 3 --max-time 20 -o "$tmp/list" "$1" || { echo "cloudflare-ranges: could not read $1" >&2; exit 2; }
    # The published lists may end without a newline and may have blank lines.
    tr -d '\r' <"$tmp/list" | awk 'NF' >"$tmp/lines"
    [ -s "$tmp/lines" ] || { echo "cloudflare-ranges: $1 is empty" >&2; exit 2; }
    if grep -qvE "$2" "$tmp/lines"; then echo "cloudflare-ranges: $1 is not a list of ranges" >&2; exit 2; fi
    cat "$tmp/lines" >>"$tmp/published"
  }
  fetch "${CF_RANGES_V4:-https://www.cloudflare.com/ips-v4}" '^[0-9]+(\.[0-9]+){3}/[0-9]+$'
  fetch "${CF_RANGES_V6:-https://www.cloudflare.com/ips-v6}" '^[0-9a-f]*:[0-9a-f:]*/[0-9]+$'
  sort -o "$tmp/published" "$tmp/published"
  if ! cmp -s "$tmp/ours" "$tmp/published"; then
    echo "cloudflare-ranges: ahto_cloudflare_ranges in $role differs from Cloudflare's lists:" >&2
    comm -13 "$tmp/ours" "$tmp/published" | sed 's/^/  + /; s/$/  (published, not in the role)/' >&2
    comm -23 "$tmp/ours" "$tmp/published" | sed 's/^/  - /; s/$/  (in the role, not published)/' >&2
    echo "  edit the list, then run the deploy again (deploy/ansible/README.md)" >&2
    exit 1
  fi
  echo "cloudflare-ranges: ok ($(awk 'END {print NR}' "$tmp/ours") ranges, the same as Cloudflare publishes)"
)

# retry <command...> runs a step that downloads from the network up to 3 times, 5 s and then 10 s
# apart, and returns the last exit status. The setup container gets this same function.
retry() {
  local n rc
  for n in 1 2 3; do
    "$@" && return 0
    rc=$?
    echo "try $n of 3 failed (exit $rc): $*" >&2
    [ "$n" = 3 ] || sleep $((n * 5))
  done
  return "$rc"
}

# One Ubuntu container with systemd, a stub binary that answers /healthz (tests/stub-ahto.py) and
# the role's own Caddy repository task (ahto_caddy_repo; the Caddyfile needs a newer Caddy than
# Ubuntu's package). ansible-core is pinned to 2.21.7: 2.22 needs a newer Python than the 3.12 of
# Ubuntu 24.04 (checked 2026-12-04 against PyPI). Removed at the end. The downloads are retried;
# a setup that still fails, or a container that stops, ends the check with the container's log (#1727).
ansible_docker() {
  command -v docker >/dev/null || { echo "docker is not installed" >&2; exit 1; }
  local c=ahto-role-check img=ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391
  docker rm -f "$c" >/dev/null 2>&1 || true
  trap 'docker rm -f ahto-role-check >/dev/null 2>&1 || true' EXIT
  docker image inspect "$img" >/dev/null 2>&1 || retry docker pull -q "$img" >/dev/null
  # set -e: /ready is written only after every step worked. Without Error-Mode=any, apt-get update
  # exits 0 when some lists could not be fetched.
  docker run -d --name "$c" --privileged --cgroupns=host "$img" bash -c "$(declare -f retry)"'
    set -e
    export DEBIAN_FRONTEND=noninteractive
    apt_setup() {
      apt-get update -qq -o APT::Update::Error-Mode=any &&
        apt-get install -y -qq systemd systemd-sysv dbus python3 python3-apt python3-venv curl ca-certificates git \
          gnupg openssh-server apt-transport-https >/dev/null
    }
    retry apt_setup
    python3 -m venv --system-site-packages /v
    retry /v/bin/pip install -q ansible-core==2.21.7
    touch /ready; exec /sbin/init' >/dev/null
  local i
  for i in $(seq 1 90); do
    docker exec "$c" test -f /ready 2>/dev/null && break
    [ "$(docker inspect -f '{{.State.Running}}' "$c" 2>/dev/null)" = true ] || break
    sleep 5
  done
  docker exec "$c" test -f /ready 2>/dev/null || { echo "container did not come up; the end of its log:" >&2; docker logs --tail 60 "$c" >&2 || true; exit 1; }
  docker cp deploy/ansible "$c:/work"
  # The role copies these two from the checkout's scripts/ folder, four levels above it.
  docker exec "$c" mkdir -p /scripts
  docker cp scripts/health-probe.sh "$c:/scripts/" && docker cp scripts/unit-failed.sh "$c:/scripts/"
  docker exec "$c" sh -c 'mkdir -p /opt/stub && cp /work/tests/stub-ahto.py /opt/stub/ahto && chmod +x /opt/stub/ahto
    printf "[ahto]\nlocalhost ansible_connection=local\n" >/inv.ini; sleep 3'
  retry docker exec "$c" /v/bin/ansible-galaxy collection install --no-deps -r /work/requirements.yml -p /col >/dev/null
  local run='cd /work && ANSIBLE_COLLECTIONS_PATH=/col ANSIBLE_CONFIG=/work/ansible.cfg /v/bin/ansible-playbook -i /inv.ini playbooks/ahto.yml -e ahto_binary_source=path -e ahto_binary_path=/opt/stub/ahto -e ahto_caddy_repo=true'
  local out
  out=$(docker exec "$c" sh -c "$run" 2>&1) || { echo "$out" | tail -30 >&2; exit 1; }
  echo "converge passes"
  docker exec "$c" caddy version
  # The service may need a moment after the first start.
  docker exec "$c" sh -c 'for i in 1 2 3 4 5 6 7 8 9 10; do curl -fs http://127.0.0.1/api/healthz && exit 0; sleep 1; done; exit 1'
  echo "/api/healthz answers through Caddy"
  # Only the service and its group may enter the config and the lake (study 0139).
  out=$(docker exec "$c" stat -c '%a %U:%G %n' /etc/ahto /var/lib/ahto/lake)
  [ "$out" = "750 root:ahto /etc/ahto
750 ahto:ahto /var/lib/ahto/lake" ] || { echo "the config or the lake is open to other users: $out" >&2; exit 1; }
  echo "the config and the lake are closed to other users"
  # A host with only the released binary: the probe runs, a failed unit reaches the alert script, and
  # the speed pass, which needs the whole checkout, is skipped.
  docker exec "$c" systemctl start ahto-health-probe.service || { echo "the health probe does not run" >&2; docker exec "$c" journalctl -u ahto-health-probe.service -n 20 --no-pager >&2; exit 1; }
  docker exec "$c" systemctl start ahto-failed@probe-check.service || { echo "the failure alert does not run" >&2; docker exec "$c" journalctl -u 'ahto-failed@*' -n 20 --no-pager >&2; exit 1; }
  docker exec "$c" systemctl start ahto-speed.service || { echo "the speed pass fails without the checkout" >&2; exit 1; }
  [ "$(docker exec "$c" systemctl show -p ConditionResult --value ahto-speed.service)" = no ] || { echo "the speed pass was not skipped" >&2; exit 1; }
  echo "health probe and failure alert run, speed pass is skipped"
  docker exec "$c" sh -c "$run" | grep -E 'changed=0 .*failed=0' >/dev/null || { echo "second run changed something" >&2; exit 1; }
  echo "second run changes nothing"
  docker exec "$c" sh -c "$run --check" | grep -E 'changed=0 .*failed=0' >/dev/null || { echo "check mode would change something" >&2; exit 1; }
  echo "check mode reports no change"
}

helm_check() {
  command -v helm >/dev/null || { echo "helm is not installed (mise run helm:check installs it)" >&2; exit 1; }
  local chart=deploy/helm/ahto f
  helm lint "$chart"
  helm template ahto "$chart" >/dev/null
  for f in "$chart"/ci/*-values.yaml; do
    helm lint "$chart" -f "$f"
    helm template ahto "$chart" -f "$f" >/dev/null
  done
  # Every pod must set AHTO_CONFIG once, so `kubectl exec ahto crawl` uses the served lake (#712).
  helm template ahto "$chart" | grep -qc 'name: AHTO_CONFIG' || { echo "AHTO_CONFIG is missing from the Deployment" >&2; exit 1; }
  [ "$(helm template ahto "$chart" -f "$chart/ci/extra-env-values.yaml" | grep -c 'name: AHTO_CONFIG')" = 1 ] || { echo "AHTO_CONFIG rendered twice with extraEnv" >&2; exit 1; }
}

# Installs the chart in a kind cluster. The image is deploy/docker/Dockerfile's release target
# over the linux archive of a published release (AHTO_RELEASE, default the latest), checked
# against that release's SHA256SUMS, so no registry is needed. Everything it makes (the cluster,
# the image, the download) is removed at the end.
# The latest release tag from the redirect of the release page, not the REST API: the API is
# rate limited per runner IP when unauthenticated (403, #1353); the redirect is not.
latest_tag() {
  curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/inorbithr/ahto/releases/latest | sed -n 's#.*/releases/tag/##p'
}

helm_kind() {
  local t
  for t in docker kind kubectl helm curl; do
    command -v "$t" >/dev/null || { echo "$t is not installed (mise run helm:kind installs kind, kubectl and helm)" >&2; exit 1; }
  done
  local cluster=ahto-helm-smoke ns=ahto-smoke rel=ahto img=ahto-helm-smoke:local tmp arch tag
  tmp=$(mktemp -d)
  # AHTO_IMAGE is an image made from this tree (mise run docker:build), for a chart change that
  # needs code newer than the latest release (the query service). It is loaded, never removed.
  local own_img=${AHTO_IMAGE:-}
  [ -z "$own_img" ] || img=$own_img
  pf=
  # shellcheck disable=SC2064
  trap "[ -z \"\${pf:-}\" ] || { kill \$pf; wait \$pf; } 2>/dev/null; kind delete cluster --name $cluster >/dev/null 2>&1 || true; [ -n '$own_img' ] || docker rmi -f $img >/dev/null 2>&1 || true; rm -rf '$tmp'" EXIT
  case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) echo "no release archive for $(uname -m)" >&2; exit 1 ;; esac
  if [ -z "$own_img" ]; then
    tag=${AHTO_RELEASE:-$(latest_tag)}
    [ -n "$tag" ] || { echo "no release tag" >&2; exit 1; }
    echo "== image from release $tag ($arch)"
    mkdir -p "$tmp/ctx/dist"
    local base=https://github.com/inorbithr/ahto/releases/download/$tag
    curl -fsSL -o "$tmp/ctx/dist/ahto-linux-$arch.tar.gz" "$base/ahto-linux-$arch.tar.gz"
    curl -fsSL -o "$tmp/SHA256SUMS" "$base/SHA256SUMS"
    (cd "$tmp/ctx/dist" && grep " ahto-linux-$arch.tar.gz\$" "$tmp/SHA256SUMS" | sha256sum -c -)
    cp deploy/docker/Dockerfile "$tmp/ctx/Dockerfile"
    docker build --target release --build-arg "TARGETARCH=$arch" --build-arg "AHTO_VERSION=$tag" -t "$img" "$tmp/ctx" >/dev/null
  fi
  echo "== kind cluster"
  kind create cluster --name "$cluster" --wait 180s
  kind load docker-image "$img" --name "$cluster"
  local set=(--namespace "$ns" --create-namespace --set "image.repository=${img%%:*}" --set "image.tag=${img##*:}"
    --set image.pullPolicy=Never --set resources.requests.cpu=100m --set resources.requests.memory=256Mi
    --set persistence.size=1Gi)
  fail() { kubectl -n "$ns" get all,pvc -o wide || true; kubectl -n "$ns" describe pods || true; kubectl -n "$ns" logs -l app.kubernetes.io/instance=$rel --tail=100 || true; exit 1; }
  # A crawl inside the pod proves the read-only root filesystem and the /tmp emptyDir are
  # enough: git clones, the parse stage and the lake all write under /data and /tmp only.
  # AHTO_CRAWL_URL (default a small public repo) needs egress from the pod.
  crawl_check() {
    echo "== crawl in the pod (read-only root, /tmp emptyDir)"
    kubectl -n "$ns" exec "deploy/$svc" -- ahto crawl --lock-timeout 2m "${AHTO_CRAWL_URL:-https://github.com/inorbithr/homebrew-tap}" || fail
    # Judge from the gateway's side: the lake the pod serves (lake.dir in ahto.yaml, /data/lake)
    # must hold the crawl, and the default CLI lake must not exist. Two CLI execs alone cannot
    # tell, as both would fall back to the same default dir without AHTO_CONFIG.
    kubectl -n "$ns" exec "deploy/$svc" -- test -e /data/lake/manifest/current || { echo "the crawl is not in the served lake /data/lake" >&2; fail; }
    ! kubectl -n "$ns" exec "deploy/$svc" -- test -e /data/share/ahto/lake || { echo "a crawl wrote the CLI default lake, not the served one" >&2; fail; }
    local n restarts
    n=$(kubectl -n "$ns" exec "deploy/$svc" -- ahto query sql -o csv "select count(*) from commits" | tail -1 | tr -d '\r"')
    echo "commits in the served lake: $n"
    [ "${n:-0}" -gt 0 ] 2>/dev/null || { echo "no commits in the served lake" >&2; fail; }
    restarts=$(kubectl -n "$ns" get pod -l app.kubernetes.io/instance=$rel -o jsonpath='{.items[0].status.containerStatuses[0].restartCount}')
    echo "$restarts restarts"
    [ "$restarts" = 0 ] || { echo "the pod restarted during the crawl" >&2; fail; }
  }
  # The query service (queryService.enabled): a second Deployment that reads the gateway's
  # data claim read-only (same node, as kind has one), a bearer token from a Secret. After the
  # crawl the lake holds commits; a Flight SQL client (TestQueryServiceRemote in
  # cli/queryservice_test.go, the same helpers as the unit tests) counts them through a
  # port-forward to the Service and checks that a call without the token is refused. Needs an
  # image with `ahto query-service` (AHTO_IMAGE; a release before v0.1.9 has none) and go.
  query_check() {
    echo "== query service (Flight SQL through the Service)"
    command -v go >/dev/null || { echo "go is not installed (the Flight SQL client is a Go test)" >&2; exit 1; }
    local token qsvc port=18815
    token=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
    kubectl -n "$ns" create secret generic ahto-query-token --from-literal=token="$token" || fail
    helm upgrade "$rel" deploy/helm/ahto "${set[@]}" --set queryService.enabled=true \
      --set queryService.tokenSecret.name=ahto-query-token --wait --timeout 5m || fail
    qsvc=$(kubectl -n "$ns" get svc -l app.kubernetes.io/component=query-service -o jsonpath='{.items[0].metadata.name}')
    kubectl -n "$ns" port-forward "svc/$qsvc" "$port:8815" >/dev/null 2>&1 &
    pf=$!
    for _ in $(seq 1 30); do (echo >"/dev/tcp/127.0.0.1/$port") 2>/dev/null && break; sleep 1; done
    AHTO_QUERY_ADDR=127.0.0.1:$port AHTO_QUERY_TOKEN=$token \
      go test -tags=duckdb_arrow -count=1 -v -run '^TestQueryServiceRemote$' ./cli || fail
    kill "$pf"; wait "$pf" 2>/dev/null || true; pf=
    echo "the query service answered through the Service"
  }
  echo "== install"
  helm install "$rel" deploy/helm/ahto "${set[@]}" --wait --timeout 5m || fail
  local svc
  svc=$(kubectl -n "$ns" get svc -l app.kubernetes.io/instance=$rel -o jsonpath='{.items[0].metadata.name}')
  healthz() {
    # Through the API server's service proxy, so no port-forward process is left behind.
    kubectl get --raw "/api/v1/namespaces/$ns/services/$svc:8080/proxy/healthz" >/dev/null || fail
    echo "/healthz answers through the Service"
  }
  healthz
  helm test "$rel" -n "$ns" --timeout 2m || fail
  crawl_check
  [ -z "${AHTO_QUERY_SMOKE:-}" ] || query_check
  echo "== upgrade"
  helm upgrade "$rel" deploy/helm/ahto "${set[@]}" --set podAnnotations.smoke=upgraded --wait --timeout 5m || fail
  healthz
  helm test "$rel" -n "$ns" --timeout 2m || fail
  echo "== uninstall"
  helm uninstall "$rel" -n "$ns" --wait
  [ -z "$(kubectl -n "$ns" get deploy,svc -o name)" ] || { echo "uninstall left objects" >&2; fail; }
  kubectl -n "$ns" get pvc -o name | grep -q . || { echo "the data claim must outlive helm uninstall (resource-policy keep)" >&2; exit 1; }
  echo "data claim kept, as documented"
}

# The path of a new agent, end to end (#1147): a gateway from the release image in a container
# with sign-in on (a one-node members network, authority.member: true) and its port given as a
# flag, then, in the order a new agent's person meets them: 1 `ahto setup` (the image's own binary,
# a stand-in `claude` that records what it is asked to add) with --helper-prefix, and assertions
# on the entry and on the helper as written; 2 initialize, tools/list and source_list_repositories
# with the helper's header; 3 every JSON example of the SKILL.md that setup installed; 4 step 2
# again after a restart of the container, within 60 s; 5 `ahto task` and `ahto p2p status` inside
# the container with no flags. The MCP calls are the Go tests of src/testmcp (TestAgentPathSession,
# TestAgentPathSkills; the examples are the ones TestSkillExamplesCall sends in process). Every
# step runs and the last line names the ones that failed. AHTO_IMAGE is the image under test
# (required: the release job's ahto:smoke, or mise run docker:build's ahto:dev); AHTO_AGENT_PORT
# picks the port (default: a free one). Needs docker, go, jq, curl and python3; run by CI
# (release.yml, agent-path.yml) and on a server, never on a developer Mac. The container and the
# volume carry this process's id and are removed at the end.
agent_path() {
  local t
  for t in docker go jq curl python3; do
    command -v "$t" >/dev/null || { echo "$t is not installed" >&2; exit 1; }
  done
  local img=${AHTO_IMAGE:-}
  [ -n "$img" ] || { echo "AHTO_IMAGE is not set (the image under test)" >&2; exit 2; }
  docker image inspect "$img" >/dev/null 2>&1 || { echo "image $img does not exist here" >&2; exit 2; }
  local c=ahto-agent-path-$$ v=ahto-agent-path-$$-data tmp port failed=()
  tmp=$(mktemp -d)
  port=${AHTO_AGENT_PORT:-$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')}
  # shellcheck disable=SC2064
  trap "docker rm -f '$c' >/dev/null 2>&1 || true; docker volume rm -f '$v' >/dev/null 2>&1 || true; rm -rf '$tmp'" EXIT
  local url=http://127.0.0.1:$port/mcp
  local ahto_run=(docker run --rm -i -v "$v:/data" --entrypoint ahto "$img")
  step() { echo "== step $1: $2"; }
  fail() { echo "FAIL step $1: $2" >&2; failed+=("$1"); }

  echo "== gateway from $img on port $port (sign-in on)"
  docker volume create "$v" >/dev/null
  # The settings file the image reads by itself (XDG_CONFIG_HOME=/data/config), so the commands
  # run inside the container with no flags see the same network as serve.
  put_settings() {
    docker run --rm -i -v "$v:/data" --entrypoint sh "$img" -c 'mkdir -p /data/config/ahto && cat >/data/config/ahto/settings.yaml' <<YAML
p2p:
  enabled: true
  dht: false
  nat: {port_map: false, autonat: false, hole_punching: false}
  listen: ["/ip4/127.0.0.1/tcp/4100"]
  networks:
    - id: agentpath
$1
YAML
  }
  put_settings ""
  "${ahto_run[@]}" p2p init --network agentpath >/dev/null
  local ca
  ca=$("${ahto_run[@]}" p2p ca init --network agentpath | sed -n 's/^ca: //p')
  [ -n "$ca" ] || { echo "no CA was made" >&2; exit 1; }
  put_settings "      ca: $ca
      authority: {member: true}"
  "${ahto_run[@]}" p2p ca init --network agentpath >/dev/null
  # One small repository in the lake, crawled before the gateway starts (one writer), with a
  # real git diff of an edit to it, so step 3 sends the skill's examples with a real id, diff
  # and commit and not placeholders.
  docker run --rm -v "$v:/data" --entrypoint sh "$img" -c '
    set -e
    git init -q /data/proj && cd /data/proj
    git config user.email a@example.com && git config user.name agent
    printf "package p\n\n// Add adds.\nfunc Add(a, b int) int { return a + b }\n" >p.go
    printf "package p\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(1)\n\t}\n}\n" >p_test.go
    printf "module example.com/p\n\ngo 1.22\n" >go.mod
    git add . && git commit -q -m first && git rev-parse HEAD >/data/commit
    sed -i "s/a + b/b + a/" p.go && git diff >/data/diff && git checkout -q p.go
    ahto crawl /data/proj >/dev/null' || { echo "the sample repository was not crawled" >&2; exit 1; }
  docker run -d --name "$c" -v "$v:/data" -p "127.0.0.1:$port:$port" "$img" serve --listen "0.0.0.0:$port" --no-ui --otlp-listen off >/dev/null
  local up=
  # Up is the sign-in answering, not /healthz: the authority starts after the listener does.
  for _ in $(seq 120); do
    docker exec "$c" ahto mcp-headers --listen "127.0.0.1:$port" --member 2>/dev/null | grep -q ahto-session && { up=1; break; }
    sleep 1
  done
  [ -n "$up" ] || { docker logs --tail 30 "$c" >&2; echo "the gateway did not come up" >&2; exit 1; }

  # ---- 1: ahto setup, with the image's own binary and a stand-in claude ----
  step 1 "ahto setup --agent claude --helper-prefix \"docker exec $c\""
  local home=$tmp/home bin=$tmp/bin
  mkdir -p "$home" "$bin"
  docker cp "$c:$(docker exec "$c" sh -c 'command -v ahto')" "$bin/ahto"
  # claude mcp get ahto: no entry; claude mcp add-json --scope S ahto JSON: record S and JSON.
  cat >"$bin/claude" <<'SH'
#!/bin/sh
if [ "$1 $2" = "mcp add-json" ]; then printf '%s\n%s\n' "$4" "$6" >"$AHTO_AGENT_ENTRY"; exit 0; fi
exit 1
SH
  chmod +x "$bin/claude"
  local entry=$tmp/entry helper="" session_json="" scope="" sjson=""
  if ! HOME=$home XDG_DATA_HOME=$tmp/share XDG_CONFIG_HOME=$tmp/config PATH="$bin:$PATH" AHTO_AGENT_ENTRY=$entry \
    ahto setup --agent claude --mcp-url "$url" --helper-prefix "docker exec $c" >"$tmp/setup.out" 2>&1 </dev/null; then
    cat "$tmp/setup.out" >&2
    fail 1 "ahto setup exited with an error"
  elif [ ! -s "$entry" ]; then
    cat "$tmp/setup.out" >&2
    fail 1 "setup added no claude entry"
  else
    scope=$(sed -n 1p "$entry")
    sjson=$(sed -n 2p "$entry")
    helper=$(jq -r '.headersHelper // empty' <<<"$sjson")
    if [ "$scope" != user ]; then
      fail 1 "the entry's scope is '$scope', want user"
    elif [ "$(jq -r .url <<<"$sjson")" != "$url" ]; then
      fail 1 "the entry's url is not $url: $sjson"
    elif [ -z "$helper" ]; then
      fail 1 "the entry has no headersHelper: $sjson"
    elif ! session_json=$(sh -c "$helper" 2>"$tmp/helper.err") || ! jq -e '."ahto-session" | length > 0' <<<"$session_json" >/dev/null 2>&1; then
      fail 1 "the helper as written ($helper) prints no session: $session_json $(tail -3 "$tmp/helper.err")"
      session_json=""
    else
      echo "entry: scope $scope, url $url, helper \`$helper\` prints a session"
    fi
    # The helper is written even when the other assertions fail: step 2 tries it first.
  fi
  # A helper that does not work must not hide the later steps: they use the one #1128 proves by
  # hand (the prefix, and the port of the URL), and say so.
  local by_hand="docker exec $c ahto mcp-headers --listen 127.0.0.1:$port --member"
  if [ -z "$session_json" ]; then
    echo "note: steps 2 to 4 use the helper with the port by hand ($by_hand)" >&2
    helper=$by_hand
  fi

  # ---- 2 and 4: the calls a session allows ----
  agent_calls() { # run the helper again and make the calls of step 2
    local h
    h=$(sh -c "$helper" 2>/dev/null) && jq -e '."ahto-session" | length > 0' <<<"$h" >/dev/null &&
      AHTO_AGENT_URL=$url AHTO_AGENT_HEADERS=$h go test ./src/testmcp -run '^TestAgentPathSession$' -count=1 >"$tmp/calls.out" 2>&1
  }
  step 2 "initialize, tools/list and source_list_repositories with the helper's header"
  agent_calls || { cat "$tmp/calls.out" >&2 2>/dev/null || true; fail 2 "the calls did not answer with the helper's session"; }

  # ---- 3: the examples of the skill setup installed ----
  step 3 "every JSON example of the installed SKILL.md on the real gateway, with a real id, diff and commit"
  local skill=$home/.claude/skills/ahto-mcp/SKILL.md h3
  if [ ! -s "$skill" ]; then
    fail 3 "setup installed no $skill"
  elif ! h3=$(sh -c "$helper" 2>/dev/null) || ! docker cp "$c:/data/diff" "$tmp/diff" || ! AHTO_AGENT_URL=$url AHTO_AGENT_HEADERS=$h3 AHTO_AGENT_SKILL=$skill \
    AHTO_AGENT_DIFF=$tmp/diff AHTO_AGENT_COMMIT=$(docker exec "$c" cat /data/commit) \
    go test ./src/testmcp -run '^TestAgentPathSkills$' -count=1 >"$tmp/skills.out" 2>&1; then
    cat "$tmp/skills.out" >&2
    fail 3 "an example of the skill fails"
  fi

  # ---- 4: a restart ----
  step 4 "restart the container; the helper signs in again and the call answers within 60 s"
  local start=$SECONDS
  docker restart "$c" >/dev/null
  until agent_calls; do
    if [ $((SECONDS - start)) -ge 60 ]; then
      cat "$tmp/calls.out" >&2 2>/dev/null || true
      # The container's own output says why it did not come back (an exit, a panic, a refused log).
      docker ps -a --filter "name=^$c\$" --format '{{.Status}}' >&2 || true
      docker logs --tail 120 "$c" 2>&1 | sed 's/^/container: /' >&2 || true
      fail 4 "no answer 60 s after the restart"
      break
    fi
    sleep 2
  done

  # ---- 5: the commands inside the container, with no flags ----
  step 5 "ahto task add, task list and p2p status inside the container"
  # The gateway's port was a flag of serve, which a command run beside it cannot read; the
  # container's own address is the one thing given by the environment (AHTO_PROTOCOL_LISTEN),
  # not by a flag (#1150).
  local out ex=(docker exec -e "AHTO_PROTOCOL_LISTEN=127.0.0.1:$port" "$c")
  if ! out=$("${ex[@]}" ahto task add "agent path check" 2>&1); then
    fail 5 "task add: $out"
  elif ! out=$("${ex[@]}" ahto task list 2>&1) || ! grep -q 'agent path check' <<<"$out"; then
    fail 5 "task list: $out"
  elif ! out=$("${ex[@]}" ahto p2p status 2>&1); then
    fail 5 "p2p status: $out"
  fi

  if [ ${#failed[@]} -gt 0 ]; then
    echo "agent-path: FAILED at step(s) $(printf '%s\n' "${failed[@]}" | sort -u | paste -sd, -) on $img" >&2
    exit 1
  fi
  echo "agent-path: all 5 steps passed on $img"
}

# The binary of the claude image target (claude-release, claude-source): file capabilities
# CAP_SETUID, CAP_SETGID and CAP_CHOWN, mode 0750 and root:ahto, runnable by the user ahto and
# refused with "permission denied" to the user agent (Dockerfile, stage claude-cap-release).
# getcap is installed in a throwaway root container, so it needs network. Needs docker only.
claude_image() {
  local img=${AHTO_IMAGE:-}
  [ -n "$img" ] || { echo "claude-image: set AHTO_IMAGE=<image built from a claude-* target>" >&2; exit 2; }
  local bin=/usr/local/bin/ahto out ran
  out=$(docker run --rm --user root --entrypoint sh "$img" -c \
    "apk add -q --no-cache libcap-getcap >/dev/null && getcap $bin && stat -c '%a %U:%G' $bin") \
    || { echo "claude-image: could not read the binary's capabilities and mode: $out" >&2; exit 1; }
  local cap=${out%%$'\n'*} mode=${out##*$'\n'} c
  for c in cap_setuid cap_setgid cap_chown; do
    case $cap in *"$c"*) ;; *) echo "claude-image: $bin lacks $c: $cap" >&2; exit 1 ;; esac
  done
  case $cap in *[=+]ep*) ;; *) echo "claude-image: $bin capabilities are not effective and permitted: $cap" >&2; exit 1 ;; esac
  [ "$mode" = "750 root:ahto" ] || { echo "claude-image: $bin is '$mode', want '750 root:ahto'" >&2; exit 1; }
  docker run --rm --user ahto --entrypoint "$bin" "$img" version >/dev/null 2>&1 \
    || docker run --rm --user ahto --entrypoint "$bin" "$img" --version >/dev/null \
    || { echo "claude-image: the user ahto cannot run $bin" >&2; exit 1; }
  # The agent user is refused on two paths. (1) The shell path: a process of the agent user,
  # inside the container, starts the binary through a shell. This is the test of an agent in the
  # container. (2) The entrypoint start with CAP_DAC_OVERRIDE dropped: it tests the file mode
  # (750 root:ahto), not a path an agent can reach. runc execs a container's first process after
  # the user switch but with the runtime's default capabilities, CAP_DAC_OVERRIDE among them, so
  # with them kept that one exec passes the mode (seen 2026-12-17, issue 1773).
  local ways=("shell" "entrypoint") way
  for way in "${ways[@]}"; do
    if [ "$way" = shell ]; then
      out=$(docker run --rm --user agent --entrypoint sh "$img" -c "$bin --version" 2>&1) && ran=1 || ran=0
    else
      out=$(docker run --rm --user agent --cap-drop DAC_OVERRIDE --entrypoint "$bin" "$img" --version 2>&1) && ran=1 || ran=0
    fi
    [ "$ran" = 0 ] || { echo "claude-image: the user agent ran $bin ($way): $out" >&2; exit 1; }
    case $out in *[Pp]ermission\ denied*) ;; *) echo "claude-image: the user agent failed ($way), but not with permission denied: $out" >&2; exit 1 ;; esac
  done
  # AHTO_CLAUDE_IMAGE_FAULT is the negative control: a shell line run as root on the stub image.
  # It is refused unless AHTO_CLAUDE_IMAGE_NEGATIVE_CONTROL=1 is set too, so a fault that leaks
  # into CI or a release fails the job at once instead of weakening the check. Two faults that
  # the check must catch (each makes it exit 1):
  #   a file capability on the stub's shell: apk add -q --no-cache libcap-setcap && setcap cap_net_bind_service+eip /bin/busybox
  #   another uid for the agent user: sed -i 's/:10002:/:10003:/' /etc/passwd && chown -R 10003 /data/agent
  if [ -n "${AHTO_CLAUDE_IMAGE_FAULT:-}" ] && [ "${AHTO_CLAUDE_IMAGE_NEGATIVE_CONTROL:-}" != 1 ]; then
    echo "claude-image: AHTO_CLAUDE_IMAGE_FAULT is set without AHTO_CLAUDE_IMAGE_NEGATIVE_CONTROL=1; it is only for the negative control" >&2
    exit 2
  fi
  claude_run_caps "$img" "${AHTO_CLAUDE_IMAGE_FAULT:-}" || exit 1
  echo "claude-image: the gateway starts the agent program as agent with no capabilities (CapInh, CapPrm, CapEff, CapAmb 0)"
  echo "claude-image: capabilities $cap, mode $mode, ahto runs it, agent is refused on $img"
}

# The real path: the gateway (the ahto user, with the file capabilities) starts the agent program
# as the agent user for one run, `ahto agent run`, and the program, a stub at /usr/local/bin/claude
# in a throwaway image made from $1, records its user and the four capability sets of
# its own /proc/$$/status. All four must be 0 and the user agent. $2 is a shell line the stub image
# runs as root after the stub is written: empty for the check, and a fault for the negative
# control (the stub given file capabilities, for example). Everything it makes is named with
# this process's id and removed at the end.
claude_run_caps() (
  # A subshell, so its EXIT trap runs when it ends and never replaces the caller's trap.
  local img=$1 fault=$2 n=ahto-claude-image-$$ out
  # shellcheck disable=SC2064
  trap "docker rm -f '$n' >/dev/null 2>&1 || true; docker rmi -f '$n' >/dev/null 2>&1 || true" EXIT
  docker rm -f "$n" >/dev/null 2>&1 || true
  # The stub: --version for the gateway's check; for a run it writes what it holds into the
  # agent's home (the only place the agent user can write) and answers like an agent that is done.
  local ctx
  ctx=$(mktemp -d)
  cat >"$ctx/claude" <<'STUB'
#!/bin/sh
case "$1" in --version) echo "2.1.341 (stub)"; exit 0;; esac
# $$ is this shell, the agent program itself; a child's /proc/self would be another process.
{ grep -E '^Cap(Inh|Prm|Eff|Amb)' /proc/$$/status; awk '/^Uid:/ {print $2}' /proc/$$/status; } > /data/agent/caps
echo '{"type":"result","result":"ok"}'
STUB
  printf 'FROM %s\nUSER root\nCOPY claude /usr/local/bin/claude\nRUN chmod 0755 /usr/local/bin/claude && %s\nUSER ahto\n' "$img" "${fault:-true}" >"$ctx/Dockerfile"
  docker build -q -t "$n" "$ctx" >/dev/null || { rm -rf "$ctx"; echo "claude-image: could not build the stub image" >&2; exit 1; }
  rm -rf "$ctx"
  # Loopback and no remote clients, so the run needs no sign-in (the image opens the gateway to
  # the network, which makes a run need an admin).
  docker run -d --name "$n" -e AHTO_AGENTS_ENABLED=true -e AHTO_PROTOCOL_ALLOW_REMOTE=false "$n" \
    serve --listen 127.0.0.1:8099 --no-ui --otlp-listen off >/dev/null
  local i
  for i in $(seq 1 30); do docker exec "$n" wget -q -O /dev/null http://127.0.0.1:8099/healthz 2>/dev/null && break; sleep 1; done
  docker exec "$n" sh -c 'git init -q /data/proj && cd /data/proj && git config user.email a@example.com && git config user.name a && echo x >f && git add f && git commit -q -m m' \
    || { echo "claude-image: could not make the sample repository" >&2; exit 1; }
  out=$(docker exec "$n" ahto agent --listen 127.0.0.1:8099 run claude /data/proj "say ok" 2>&1) \
    || { echo "claude-image: the gateway's run of the stub failed: $out" >&2; exit 1; }
  out=$(docker exec -u agent "$n" cat /data/agent/caps 2>&1) \
    || { echo "claude-image: the stub left no record (the gateway did not run it as agent): $out" >&2; exit 1; }
  local want
  want=$(printf 'CapInh:\t0000000000000000\nCapPrm:\t0000000000000000\nCapEff:\t0000000000000000\nCapAmb:\t0000000000000000\n10002')
  [ "$out" = "$want" ] || { echo "claude-image: the agent program holds capabilities or runs as another user: $out" >&2; exit 1; }
)

case ${1:-} in
  terraform) terraform_check ;;
  ansible) ansible_check ;;
  ansible-guard) ansible_guard ;;
  ansible-docker) ansible_docker ;;
  cloudflare-ranges) cloudflare_ranges ;;
  helm) helm_check ;;
  helm-kind) helm_kind ;;
  agent-path) agent_path ;;
  claude-image) claude_image ;;
  *) echo "usage: $0 terraform|ansible|ansible-guard|ansible-docker|cloudflare-ranges|helm|helm-kind|agent-path|claude-image" >&2; exit 2 ;;
esac
