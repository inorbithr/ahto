# ahto Helm chart

Runs the ahto gateway (web app, API and MCP server) as one pod with its lake on a
volume. The image is the one `deploy/docker/Dockerfile` builds
(`ghcr.io/inorbithr/ahto`). Atlas: PRD 0011.

## Install

```sh
helm install ahto ./deploy/helm/ahto --namespace ahto --create-namespace \
  --set image.tag=0.1.8
kubectl -n ahto port-forward svc/ahto 8080:8080   # then open http://127.0.0.1:8080
helm test ahto -n ahto                            # asks /readyz through the Service
```

The image tag has no `v`: the release workflow pushes `ghcr.io/inorbithr/ahto:0.1.8` for the
git tag `v0.1.8`. Every object is named `<release>-ahto`, except that a release name which
already contains `ahto` (like `ahto`) gives just that name, so here the Service, the Deployment
and the claim are all `ahto`. With `helm install demo ...` the Service is `svc/demo-ahto`;
`helm status` and the install notes print the name.

### Before the first published image

No release has pushed the image yet, and the default tag is the chart's `appVersion`
(`latest`), so a plain install leaves the pod in `ImagePullBackOff`. Build the image and load it
into your cluster instead:

```sh
docker build -f deploy/docker/Dockerfile -t ahto:dev .
k3d image import ahto:dev -c <cluster>        # or: kind load docker-image ahto:dev
helm install ahto ./deploy/helm/ahto --namespace ahto --create-namespace \
  --set image.repository=ahto --set image.tag=dev --set image.pullPolicy=Never
```

On a registry you push to, set `image.repository` and `image.tag` and leave the pull policy.

The gateway has no sign-in. The Service is a ClusterIP and the ingress is off. Put your own
authenticating proxy in front before any ingress host is reachable from outside.

## Upgrade, uninstall

```sh
helm upgrade ahto ./deploy/helm/ahto -n ahto --reuse-values --set image.tag=0.1.9
helm uninstall ahto -n ahto
```

An upgrade stops the old pod before it starts the new one (strategy `Recreate`). DuckDB
allows one writer per file, so two pods must never run on the same volume. For the same
reason `replicaCount` is capped at 1 in `values.schema.json`.

The chart keeps the data claim on `helm uninstall` (`helm.sh/resource-policy: keep`). Delete it
yourself when you are done: `kubectl -n ahto delete pvc ahto` (`<release>-ahto` for another release name).

## The query service (optional)

`queryService.enabled=true` adds a second Deployment and Service that run `ahto query-service`
(the lake's SQL over Arrow Flight SQL, port 8815; see docs/querying.md). It is off by default.
It needs a Secret with the bearer token (`queryService.tokenSecret.name`, key `token`) and
refuses to start without it. A `kubernetes.io/tls` Secret in `queryService.tlsSecretName` makes
the listener TLS. The pod mounts the lake volume read-only; a ReadWriteOnce claim can be shared
with the gateway pod only on the same node, so use `queryService.existingClaim` for a copy of
the lake that your cluster can mount elsewhere. Its pods carry their own selector labels, so
the gateway Service never reaches them.

## Values

The full list with comments is `values.yaml`; `values.schema.json` types it, and an unknown
top-level key fails `helm lint`.

| Key | Default | What |
| --- | --- | --- |
| `image.repository`, `image.tag`, `image.digest`, `image.pullPolicy` | `ghcr.io/inorbithr/ahto`, chart `appVersion`, none, `IfNotPresent` | The image. A digest wins over the tag. |
| `replicaCount` | `1` | One only (single-writer DuckDB). |
| `config` | log json, `lake.dir: /data/lake` | The `ahto.yaml`, rendered to a ConfigMap at `/etc/ahto/ahto.yaml`. |
| `args` | `serve --listen 0.0.0.0:8080` | Arguments after `ahto --config /etc/ahto/ahto.yaml`. |
| `debugIngest` | off | Remote telemetry intake for the debugger: a second port (4318) and Service that take OTLP writes with a token from your Secret (`tokenSecret.name`, `.key`). Write only; the debug service stays closed. See [debugger](../../../docs/debugger.md#sending-telemetry-from-another-host-or-pod). |
| `extraEnv`, `extraEnvFrom` | empty | Extra environment (`AHTO_*` overrides config). |
| `persistence.enabled`, `.size`, `.storageClass`, `.existingClaim`, `.accessModes` | on, `20Gi`, cluster default, none, `ReadWriteOnce` | The `/data` volume. Off means an emptyDir. |
| `service.type`, `service.port` | `ClusterIP`, `8080` | The Service. |
| `p2p.announceHost`, `p2p.announcePort`, `p2p.announce` | empty, `0` (the port), empty | What peers outside the cluster dial; becomes `config.p2p.announce`. See "P2P". |
| `p2p.enabled`, `p2p.port`, `p2p.service.type`, `p2p.service.annotations` | `false`, `4100`, `ClusterIP`, empty | The P2P port: TCP and UDP (QUIC) container ports and a second Service `<fullname>-p2p`. See "P2P". |
| `ingress.enabled`, `.className`, `.hosts`, `.tls`, `.annotations` | off | Optional ingress. `hosts` is a list: one entry per name, so the site can answer under two names at once (`ci/ingress-two-names-values.yaml`, RFC 0055); list every name in `tls[].hosts` too. |
| `resources` | 500m / 2Gi request, 8Gi limit | Tune from your crawl size. |
| `probes.startup`, `.liveness`, `.readiness` | `/healthz`, `/healthz`, `/readyz` | Timing only; paths are in the template. |
| `podSecurityContext`, `securityContext` | uid 10001, non-root, read-only root, drop ALL, seccomp RuntimeDefault, fsGroup | Hardening. |
| `extraVolumes`, `extraVolumeMounts` | empty | A CA bundle, a credential file. |
| `serviceAccount.*`, `podAnnotations`, `podLabels`, `nodeSelector`, `tolerations`, `affinity`, `priorityClassName`, `imagePullSecrets`, `nameOverride`, `fullnameOverride` | empty | The usual. |

The first start of a new volume syncs the advisory feeds in the background; until one has synced a
posture answer says unknown, not grade A. Run it once by hand with `kubectl exec <pod> -- ahto security sync`,
or keep it off with `AHTO_LAKE_SECURITY_FIRST_SYNC=false` (an air-gapped cluster).

Writable paths with a read-only root: `/data` (the volume) and `/tmp` (an emptyDir).

## Check it (no cluster needed)

```sh
mise run helm:check
```

It runs `helm lint` (which also checks `values.schema.json`) and `helm template` with the
defaults and with every `ci/*-values.yaml`. It is also the `helm:check` entry of `ci/checks.json`.

`mise run helm:kind` (scripts/deploy-check.sh `helm-kind`) installs the chart in a throwaway kind
cluster with the image built from the latest release, asks `/healthz` through the Service, runs
`helm test`, upgrades and uninstalls. It needs docker, so CI runs it
(`.github/workflows/helm-kind.yml`, when this chart changes), not a developer Mac.
`AHTO_IMAGE=<image> AHTO_QUERY_SMOKE=1 mise run helm:kind` runs it with an image built from the
tree and also enables `queryService`, then counts the crawled commits with a Flight SQL client
through the Service (needs go; the latest release has no `query-service` yet).

## Add a value

1. Add the key to `values.yaml` with a comment saying what it does and why the default.
2. Add it to `values.schema.json` (keep `additionalProperties: false` at the top, so typos fail).
3. Use it in a template under `templates/`.
4. If it changes the shape of the output (a new object, a switch), add `ci/<name>-values.yaml`;
   `mise run helm:check` picks every `ci/*-values.yaml` up by itself.
5. Add a row to the table above.

## Add a template

Copy `templates/service.yaml`. Every object takes its name from `include "ahto.fullname" .`
and its labels from `include "ahto.labels" .`; both are in `templates/_helpers.tpl`. Put a new
helper there, not inline. A new workload that opens the lake must keep the single-writer rule:
no second pod on the same `/data`.

## Not here yet

- A CI job for lint, template and a kind smoke (follow-up issue; `.github/` is not part of this chart's PR).
- The DuckDB query service of ahto-light (PRD 0011, issue #701), which will be a second
  Deployment in this chart.
- Probes assume the image's `/healthz` and `/readyz` (`src/protocol/http.go`).

## P2P

Set `p2p.enabled=true` to open the P2P port on the pod and get the `<fullname>-p2p` Service
(TCP and UDP on `p2p.port`). The gateway Service stays as it was. For peers outside the
cluster use `p2p.service.type=LoadBalancer` (both protocols on one LoadBalancer needs
Kubernetes 1.26 or newer and a provider that allows it) or `NodePort`, and give the address
peers can reach in `p2p.announceHost` (an IP or DNS name; `p2p.announcePort` when a NodePort
differs from `p2p.port`) or the full multiaddrs in `p2p.announce`. The chart writes them to
`config.p2p.announce`. Without one, the pod is known only by its private pod address and a
peer outside the cluster cannot dial it: `ahto p2p status` says so, and `ListMembers` marks
the member `no_dialable_address`. A LoadBalancer address is known only after the Service
exists, so install, read it (`kubectl get svc <fullname>-p2p`), then `helm upgrade` with
`--set p2p.announceHost=<address>`. See `ci/p2p-values.yaml` and docs/p2p.md.

To read status in the pod: `kubectl exec deploy/ahto -- ahto p2p status`. The image runs an admin
listener on `127.0.0.1:8081` inside the pod that serves `P2PService` only; the chart never
publishes it (no containerPort, no Service port), so only `kubectl exec` reaches it. With
sign-in on the command asks the main port as an admin instead.

For sidecars in the pod, put a token in a Secret and pass it as `AHTO_PROTOCOL_WRITE_TOKEN` through
`extraEnvFrom`: the admin listener then needs it in the `Ahto-Write` header for every write; reads
need none. Off by default.

To join a network from an invite, run `ahto p2p join` in the pod:

```sh
kubectl exec -it deploy/ahto -- ahto p2p join --invite <invite> --fingerprint <fp>
kubectl rollout restart deploy/ahto
```

It writes `settings.yaml`, the node key and the log into the data volume (`/data`), so the
volume must be a PVC (`persistence.enabled`). `p2p join` is refused when `config.p2p.networks`
is set in the chart config, so leave that out and let the joined network come from the saved
settings. A running gateway only holds the networks it started with, so restart after the join.
