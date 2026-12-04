# ahto Helm chart

Runs the ahto gateway (web app, API and MCP server) as one pod with its lake on a
volume. The image is the one `deploy/docker/Dockerfile` builds
(`ghcr.io/inorbithr/ahto`). Atlas: PRD 0011.

## Install

```sh
helm install ahto ./deploy/helm/ahto --namespace ahto --create-namespace \
  --set image.tag=v0.1.8
kubectl -n ahto port-forward svc/ahto-ahto 8080:8080   # then open http://127.0.0.1:8080
helm test ahto -n ahto                                 # asks /readyz through the Service
```

The gateway has no sign-in. The Service is a ClusterIP and the ingress is off. Put your own
authenticating proxy in front before any ingress host is reachable from outside.

## Upgrade, uninstall

```sh
helm upgrade ahto ./deploy/helm/ahto -n ahto --reuse-values --set image.tag=v0.1.9
helm uninstall ahto -n ahto
```

An upgrade stops the old pod before it starts the new one (strategy `Recreate`). DuckDB
allows one writer per file, so two pods must never run on the same volume. For the same
reason `replicaCount` is capped at 1 in `values.schema.json`.

The chart keeps the data claim on `helm uninstall` (`helm.sh/resource-policy: keep`). Delete it
yourself when you are done: `kubectl -n ahto delete pvc ahto-ahto`.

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
| `extraEnv`, `extraEnvFrom` | empty | Extra environment (`AHTO_*` overrides config). |
| `persistence.enabled`, `.size`, `.storageClass`, `.existingClaim`, `.accessModes` | on, `20Gi`, cluster default, none, `ReadWriteOnce` | The `/data` volume. Off means an emptyDir. |
| `service.type`, `service.port` | `ClusterIP`, `8080` | The Service. |
| `ingress.enabled`, `.className`, `.hosts`, `.tls`, `.annotations` | off | Optional ingress. |
| `resources` | 500m / 2Gi request, 8Gi limit | Tune from your crawl size. |
| `probes.startup`, `.liveness`, `.readiness` | `/healthz`, `/healthz`, `/readyz` | Timing only; paths are in the template. |
| `podSecurityContext`, `securityContext` | uid 10001, non-root, read-only root, drop ALL, seccomp RuntimeDefault, fsGroup | Hardening. |
| `extraVolumes`, `extraVolumeMounts` | empty | A CA bundle, a credential file. |
| `serviceAccount.*`, `podAnnotations`, `podLabels`, `nodeSelector`, `tolerations`, `affinity`, `priorityClassName`, `imagePullSecrets`, `nameOverride`, `fullnameOverride` | empty | The usual. |

Writable paths with a read-only root: `/data` (the volume) and `/tmp` (an emptyDir).

## Check it (no cluster needed)

```sh
mise run helm:check
```

It runs `helm lint` (which also checks `values.schema.json`) and `helm template` with the
defaults and with every `ci/*-values.yaml`.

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
