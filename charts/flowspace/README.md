# flowspace Helm chart

Deploys the flowspace server, PostgreSQL (pgvector), MinIO, the flowjet agent,
and optionally the web UI. The server and agent share one S3 workspace tree, so
files written through the API and by the agent appear together.

Commands below run from the repository root.

## Install

The chart uses images published to Aliyun ACR:
`registry.cn-hangzhou.aliyuncs.com/lacogito/flowspace-server` and `flowspace-web`.
The release workflow logs in with `ALIYUN_REGISTRY_USERNAME` /
`ALIYUN_REGISTRY_PASSWORD` (same secrets as flowjet). Override
`image.repository` / `image.tag` to use your own registry.

```bash
helm upgrade --install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set flowjet.provider.apiKey=<llm-api-key> --wait
```

`flowjet.provider.apiKey` is required for agent turns. Change
`postgresql.auth.password` and `minio.auth.rootPassword` for production — the
defaults are development-only.

## Access

The Service exposes `/v1` and `/healthz`. No Ingress by default:

```bash
kubectl -n flowspace port-forward svc/flowspace 8620:8620
curl http://127.0.0.1:8620/healthz
```

To expose it externally, set all path sub-keys so the host is not clobbered:

```bash
helm upgrade flowspace ./charts/flowspace \
  --set ingress.enabled=true \
  --set ingress.hosts[0].host=flowspace.example.com \
  --set ingress.hosts[0].paths[0].path=/ \
  --set ingress.hosts[0].paths[0].pathType=Prefix
```

## Web UI (optional)

```bash
helm upgrade flowspace ./charts/flowspace \
  --set web.enabled=true

kubectl -n flowspace port-forward svc/flowspace-web 8080:80  # http://127.0.0.1:8080/
```

Uses the published ACR web image by default. For a local build, pass
`--set web.image.repository=flowspace-web --set web.image.tag=local` after
`docker build -t flowspace-web:local -f web/Dockerfile .`.

The UI uses `/v1` on the same origin. With a shared Ingress, `/v1` and
`/healthz` go to the server and everything else to the UI. For cross-origin
setups, set `web.config.apiBase` to the API's full `/v1` URL and add the UI
origin to `config.corsAllowedOrigins`.

## Customize the agent

With the default rendered config (`flowjet.config.fromFiles=false`):

```yaml
flowjet:
  agent:
    name: Acme Agent
    rules:
      - 'Save final deliverables as files directly under "deliverables/".'
      - 'Keep temporary artifacts under "working/" or "output/".'
    identity:
      creator: Acme                # "" = no "invented by" byline
      roleDescription: an autonomous agent in Acme Workspace
  watchedSubdirs: "input,working,output,deliverables,materials"
```

Keep `deliverables` in `watchedSubdirs` — only those folders sync back to the
S3 tree visible in flowspace.

Sandbox is on by default with **no network isolation**: `landlock` confines
files, pod egress is unchanged. `flowjet.nano.sandbox.network=true` switches to
bwrap (all egress denied); `flowjet.nano.sandbox.networkPolicy` accepts an
optional policy object. Agent state stays on the PVC (`FLOWJET_HOME` and
`SOOTHE_HOME` are pinned to `/flowjet`).

## Use your real `~/.flowjet/config`

Generate a gitignored values file that embeds your config and `${VAR}` values:

```bash
python3 scripts/gen-local-values.py     # writes charts/flowspace/values.local.yaml
docker build -t flowspace-server:local -f server/Dockerfile server
helm upgrade --install flowspace ./charts/flowspace -n flowspace \
  --create-namespace -f ./charts/flowspace/values.local.yaml --wait
```

The generated file contains real keys and is never packaged. The generator
adapts the desktop config for Linux (sandbox on, landlock, no network policy)
without modifying your source files. `FLOWSPACE_FLOWJET_NETWORK=1` enables
network isolation; `FLOWSPACE_FLOWJET_SANDBOX=0` disables the sandbox. You can
also pass files directly with `--set-file flowjet.config.nanoContent=...` and
`sootheContent=...`; minimal examples are in
[`config/templates/`](config/templates/).

> With `fromFiles=true`, **both** `nanoContent` and `sootheContent` are required —
> the chart fails the render if either is empty. After `helm upgrade`, restart
> the agent pod (`kubectl -n flowspace rollout restart deploy/flowspace-flowjet`):
> config mounts use `subPath`, which does not live-update.

## External services

```bash
helm install flowspace ./charts/flowspace \
  --set postgresql.enabled=false \
  --set externalDatabase.dsn="postgres://user:pass@db.example.com:5432/flowspace?sslmode=require" \
  --set minio.enabled=false \
  --set externalS3.endpoint=s3.example.com:443 \
  --set externalS3.accessKey=... --set externalS3.secretKey=... \
  --set externalS3.bucket=flowspace
```

External agent: `--set flowjet.enabled=false --set config.acpAgentUrl=ws://my-flowjet:8618/acp`.
Credentials can also come from a pre-created Secret: `--set existingSecret=my-secret`
(keys `dsn`, `s3AccessKey`, `s3SecretKey`, `embeddingApiKey`).

## Key values

| Value | Default | Description |
|---|---|---|
| `image.repository` / `image.tag` | ACR `lacogito/flowspace-server` / appVersion | Server image |
| `*.image.pullPolicy` | `IfNotPresent` | All bundled images |
| `service.port` | `8620` | HTTP port |
| `config.basePath` / `config.corsAllowedOrigins` | `""` | Reverse-proxy prefix / CORS allowlist |
| `config.sseHeartbeatInterval` | `"10s"` | Comment heartbeat on silent `/events` streams; keep below client read-idle timeouts |
| `flowjet.enabled` | `true` | Bundle the agent |
| `flowjet.image.tag` | `2.4.1` | Agent image tag |
| `flowjet.provider.apiKey` | `""` | LLM key (or `flowjet.existingSecret`) |
| `flowjet.agent.*` / `watchedSubdirs` | Flowspace defaults | Agent identity, rules, S3-synced folders |
| `flowjet.nano.sandbox.enabled` | `true` | File isolation |
| `flowjet.nano.sandbox.network` | `false` | `true` isolates all egress via bwrap |
| `flowjet.config.fromFiles` | `false` | Use verbatim local config |
| `postgresql.enabled` / `minio.enabled` | `true` | Bundle Postgres / MinIO |
| `ingress.enabled` / `web.enabled` | `false` | Expose via Ingress / deploy web UI |

See [`values.yaml`](values.yaml) for all options; extra `FLOWSPACE_*` settings
can go in `extraEnv`.

## Validate

```bash
helm lint ./charts/flowspace
helm template flowspace ./charts/flowspace
```
