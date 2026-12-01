# flowspace Helm chart

Deploys [flowspace](../..) on Kubernetes: the server, PostgreSQL (pgvector),
MinIO (S3), a bucket-creation init step, and the **flowjet** ACP agent. The
server and flowjet share one S3 workspace tree, so files written by the API and
by the agent appear together. `FLOWSPACE_ACP_AGENT_URL` is wired automatically.

## Install

Build and push the server image first (the chart does not build it):

```bash
docker build -t <registry>/flowspace-server:0.1.0 . && docker push <registry>/flowspace-server:0.1.0

helm upgrade --install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set image.repository=<registry>/flowspace-server \
  --set flowjet.provider.apiKey=<llm-api-key> --wait
```

Set `flowjet.provider.apiKey` so agent turns can reach a model. Override
`postgresql.auth.password` and `minio.auth.rootPassword` for production (the
defaults are development-only).

## Access

No Ingress by default — port-forward the Service and open
**http://127.0.0.1:8620/**:

```bash
kubectl -n flowspace port-forward svc/flowspace 8620:8620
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

## Enable the bundled web dashboard

The **lemon-slime** dashboard is a build-less SPA embedded in the server binary
(`go:embed`) — no extra image, pod, or CDN. Enable it with one flag; it is
served at `/` by the same Service/Ingress as the API. Disabled by default.

```bash
helm upgrade --install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set web.enabled=true --wait
```

`helm` NOTES print the access URL. `config.enableWeb=true` is a
backward-compatible alias. **Keep `config.basePath` empty** (default): the
embedded SPA calls the API at `/v1` and cannot follow a custom prefix.

The dashboard is workspace-first: manage workspaces, browse/edit S3 files and
folders, and run sessions scoped to the active workspace, plus tasks and memory
search. See the [main README](../../README.md#kubernetes--helm) for the feature
list.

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

With `flowjet.config.fromFiles=true` your verbatim local config is used instead
and these `flowjet.agent.*` values are ignored — put them in your local files.

## Local deploy with your real `~/.flowjet/config`

To use your full local flowjet config instead of the simplified chart-rendered
one, generate a gitignored values file that embeds it (with all `${VAR}`
placeholders filled from your shell env), then install:

```bash
python3 scripts/gen-local-values.py          # writes charts/flowspace/values.local.yaml
docker build -t flowspace-server:local .
helm upgrade --install flowspace ./charts/flowspace -n flowspace \
  --create-namespace -f ./charts/flowspace/values.local.yaml --wait
```

The generated file holds real keys and is excluded from git and packaged charts.
The generator also adapts the macOS desktop config for the Linux container: it
disables `sandbox.enabled` (the macOS-only `os_sandbox`/Seatbelt backend has no
bwrap/Landlock tier in the container and otherwise aborts every agent turn with
`OsSandboxCapabilityError`). Your `~/.flowjet/config` source is never modified.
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
| `web.enabled` | `false` | Serve the embedded dashboard at `/` |
| `config.basePath` | `""` | API prefix; keep empty for the dashboard |
| `flowjet.enabled` | `true` | Bundle the flowjet ACP agent |
| `flowjet.provider.apiKey` | `""` | LLM key (or `flowjet.existingSecret`) |
| `flowjet.agent.name` / `rules` / `identity` | Flowspace persona | Agent identity & deliverables rules |
| `flowjet.watchedSubdirs` | `input,working,output,deliverables,materials` | S3-synced folders (keep `deliverables`) |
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
