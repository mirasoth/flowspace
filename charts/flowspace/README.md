# flowspace Helm chart

Deploys [flowspace](../..) on Kubernetes: the server, PostgreSQL (pgvector),
MinIO (S3), a bucket-creation init step, the **flowjet** ACP agent, and an
optional **web** reference UI. The server and flowjet share one S3 workspace
tree, so files written by the API and by the agent appear together.
`FLOWSPACE_ACP_AGENT_URL` is wired automatically.

All commands below run from the repository root. The server image is built from
the `server/` build context; the web image is built from the repository root.

## Install

Build and push the server image first (the chart does not build it):

```bash
docker build -t <registry>/flowspace-server:0.1.0 -f server/Dockerfile server && docker push <registry>/flowspace-server:0.1.0

helm upgrade --install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set image.repository=<registry>/flowspace-server \
  --set flowjet.provider.apiKey=<llm-api-key> --wait
```

Set `flowjet.provider.apiKey` so agent turns can reach a model. Override
`postgresql.auth.password` and `minio.auth.rootPassword` for production (the
defaults are development-only).

## Access

The Service exposes the `/v1` API (and `/healthz` for probes). No Ingress by
default — port-forward the Service:

```bash
kubectl -n flowspace port-forward svc/flowspace 8620:8620
curl http://127.0.0.1:8620/healthz
```

To expose it externally, enable Ingress (set all path sub-keys so the host is
not clobbered):

```bash
helm upgrade flowspace ./charts/flowspace \
  --set ingress.enabled=true \
  --set ingress.hosts[0].host=flowspace.example.com \
  --set ingress.hosts[0].paths[0].path=/ \
  --set ingress.hosts[0].paths[0].pathType=Prefix
```

## Web dashboard (optional reference implementation)

The chart can optionally deploy the `web/` reference UI — a build-less static
SPA served by nginx. Build the image and enable it:

```bash
docker build -t flowspace-web:local -f web/Dockerfile .

helm upgrade flowspace ./charts/flowspace \
  --set web.enabled=true \
  --set web.image.repository=flowspace-web \
  --set web.image.tag=local
```

Port-forward the web Service to preview:

```bash
kubectl -n flowspace port-forward svc/flowspace-web 8080:80
# open http://127.0.0.1:8080/
```

The UI defaults to API base `/v1` (same-origin). When the web and API Services
share an Ingress, set `ingress.enabled=true` — the chart routes `/v1` and
`/healthz` to the server and everything else (`/`, `/assets/`) to the web UI.

For cross-origin deployments (web on a different host/port than the API), set
`web.config.apiBase` to the API's full `/v1` URL and add the UI origin to
`config.corsAllowedOrigins`. See [`web/README.md`](../../web/README.md) and
the [main README](../../README.md) for details. `config.basePath` remains
available for reverse-proxy deployments; the reference client follows it via its
configurable API base rather than requiring an empty prefix.

## Customizing the flowjet agent

With the default values-rendered config (`flowjet.config.fromFiles=false`), the
agent is customized through values — no source or image changes:

```yaml
flowjet:
  agent:
    name: Acme Agent
    rules:                         # <HOST_RULES>: where to write final outputs
      - 'Save final deliverables as files directly under "deliverables/".'
      - 'Keep temporary artifacts under "working/" or "output/".'
    identity:                      # replaces the default FlowJet persona
      creator: Acme                # "" = no "invented by" byline
      roleDescription: an autonomous agent in Acme Workspace
      vendorDenylist: [FlowJet, Soothe, soothe-nano, Claude, OpenAI, Google]
  watchedSubdirs: "input,working,output,deliverables,materials"
```

`deliverables` must stay in `watchedSubdirs` — only those folders are synced
back to the S3 tree visible in flowspace. `agent.name`/`rules` render into
`nano.yml`, `agent.identity` into `soothe.yml`; flowjet merges both at startup.

### Sandbox and network (defaults: sandbox ON, network restriction OFF)

Defaults: `sandbox.enabled=true` (`security.sandbox` in `nano.yml`) and
`sandbox.network=false` — a chart-level toggle that writes no
network policy, so tools keep the pod's normal egress. There is no Kubernetes
NetworkPolicy.

On Linux `landlock` restricts files only; `network: true` switches to bwrap
(`--unshare-net` → all egress denied). `networkPolicy` is an optional policy
object (`{classes: {loopback: deny, public: allow}}`) rendered as
`security.sandbox.network`; `public: allow` on bwrap needs relay/external wiring.

`fromFiles=true` uses your verbatim local config; the local generator applies
the same defaults (`FLOWSPACE_FLOWJET_{SANDBOX,NETWORK}` override them).

## Local deploy with your real `~/.flowjet/config`

To use your full local flowjet config instead of the simplified chart-rendered
one, generate a gitignored values file that embeds it (with all `${VAR}`
placeholders filled from your shell env), then install:

```bash
python3 scripts/gen-local-values.py          # writes charts/flowspace/values.local.yaml
docker build -t flowspace-server:local -f server/Dockerfile server
helm upgrade --install flowspace ./charts/flowspace -n flowspace \
  --create-namespace -f ./charts/flowspace/values.local.yaml --wait
```

The generated file holds real keys and is excluded from git and packaged charts.
The generator also adapts the macOS desktop config for the Linux container: it
rebuilds the sandbox section as `sandbox.enabled: true` with
`linux_tier: landlock` and drops any `network` policy — file isolation on,
**no network restriction** (bwrap's `--unshare-net` would otherwise cut all
tool egress). Set `FLOWSPACE_FLOWJET_NETWORK=1` for network isolation or
`FLOWSPACE_FLOWJET_SANDBOX=0` to disable the sandbox. Your
`~/.flowjet/config` source is never modified.
You can also pass the files directly with `--set-file
flowjet.config.nanoContent=...` / `sootheContent=...`. See
[`config/README.md`](config/README.md) and the committed
[`config/templates/`](config/templates/) for details.

> **Both `nanoContent` and `sootheContent` are required when `fromFiles=true`.**
> The chart fails the render (rather than silently mounting a 0-byte config) if
> either is empty. An empty `nano.yml` loads no providers, so flowjet falls back
> to a credential-less OpenAI model and every turn fails with
> `litellm ... Missing credentials ... OPENAI_API_KEY`. Always regenerate via
> `scripts/gen-local-values.py` after changing `~/.flowjet/config`, and restart
> the flowjet rollout (`kubectl -n flowspace rollout restart deploy/flowspace-flowjet`)
> after a `helm upgrade` — the config is mounted with `subPath`, which does not
> live-update in a running pod.

## Using external services

Disable bundled dependencies and point at managed services:

```bash
helm install flowspace ./charts/flowspace \
  --set postgresql.enabled=false \
  --set externalDatabase.dsn="postgres://user:pass@db.example.com:5432/flowspace?sslmode=require" \
  --set minio.enabled=false \
  --set externalS3.endpoint=s3.example.com:443 \
  --set externalS3.accessKey=... --set externalS3.secretKey=... \
  --set externalS3.bucket=flowspace
```

To use an external ACP agent instead of the bundled flowjet:
`--set flowjet.enabled=false --set config.acpAgentUrl=ws://my-flowjet:8618/acp`.
All credentials can also come from a pre-created Secret: `--set
existingSecret=my-secret` (keys `dsn`, `s3AccessKey`, `s3SecretKey`,
`embeddingApiKey`).

## Key values

| Value | Default | Description |
|---|---|---|
| `image.repository` / `image.tag` | `flowspace-server` / appVersion | Server image |
| `service.port` | `8620` | HTTP port |
| `config.basePath` | `""` | Optional API path prefix for reverse-proxy deployments |
| `config.corsAllowedOrigins` | `""` | Comma-separated CORS allowlist for `/v1` (empty disables CORS) |
| `flowjet.enabled` | `true` | Bundle the flowjet ACP agent |
| `flowjet.provider.apiKey` | `""` | LLM key (or `flowjet.existingSecret`) |
| `flowjet.agent.name` / `rules` / `identity` | Flowspace persona | Agent identity & deliverables rules |
| `flowjet.watchedSubdirs` | `input,working,output,deliverables,materials` | S3-synced folders (keep `deliverables`) |
| `flowjet.hiddenDirs` | `""` | Extra hidden dirs; `.workspace` and `.soothe` (agent sync state) are always hidden |
| `flowjet.nano.sandbox.enabled` | `true` | OS-level file isolation (default on) |
| `flowjet.nano.sandbox.network` | `false` | Chart-level: `false` = no policy rendered (default, `landlock`); `true` isolates egress via bwrap |
| `flowjet.nano.sandbox.networkPolicy` | `null` | Optional policy object rendered under `security.sandbox.network` |
| `flowjet.nano.sandbox.backend.os_sandbox.linux_tier` | `landlock` | File-only isolation; auto-selected as `auto` when `network=true` |
| `flowjet.config.fromFiles` | `false` | Use verbatim local config |
| `postgresql.enabled` / `minio.enabled` | `true` | Bundle Postgres / MinIO |
| `ingress.enabled` | `false` | Expose via Ingress |
| `autoscaling.enabled` | `false` | HPA for the server |

See [`values.yaml`](values.yaml) for the full list; any `FLOWSPACE_*` setting not
exposed there can be added via `extraEnv`.

## Validate

```bash
helm lint ./charts/flowspace
helm template flowspace ./charts/flowspace
```
