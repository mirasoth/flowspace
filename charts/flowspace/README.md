# flowspace Helm chart

Kubernetes deployment for [flowspace](../..). It deploys:

- **flowspace server** — built from the repo-root `Dockerfile` (`EXPOSE 8620`)
- **PostgreSQL with pgvector** — `pgvector/pgvector:pg16` (StatefulSet + PVC)
- **MinIO** — S3-compatible object storage (StatefulSet + PVC)
- **Bucket creation** — an init container on the server pod
- **flowjet** — the ACP execution plane (Deployment + Service + ConfigMap + PVC)

flowspace drives agent sessions over ACP against flowjet. The chart deploys
flowjet in-cluster and bridges the two through the **shared S3 workspace tree**
(same pattern as miracloud `agentspace` ↔ `flowjet-agentspace`): flowspace
writes `<bucket>/workspaces/<wsId>/...` and flowjet syncs
`s3://<bucket>/workspaces` via `FLOWJET_WORKSPACE_SYNC_SOURCE`, using the same
bucket and credentials. `FLOWSPACE_ACP_AGENT_URL` is wired to the bundled
flowjet Service automatically.

## Local deploy with your real `~/.flowjet/config`

The chart ships a simplified values-rendered `nano.yml` by default. To deploy
with your **actual local flowjet agent config** (all providers, router profiles,
classifier, observability, host rules in `soothe.yml`) copied from
`~/.flowjet/config`:

Sanitized upstream config templates from the sibling `soothe` project are
committed under `config/templates/` (`nano.yml`, `soothe.yml`, `daemon.yml`) as
reference material — they contain only `${VAR}` placeholders, no credentials.

> **Never put your real config files inside the chart directory.** They are
> excluded from packaged charts by `.helmignore` (Helm does not read
> `.gitignore`), so `helm package` can never ship real keys / personal
> addresses. Supply their **contents** through values instead (below).

1. Generate a **gitignored** `values.local.yaml` that embeds both config files
   verbatim and fills every `${VAR}` placeholder from your shell env, then build
   the server image locally:

   ```bash
   python3 scripts/gen-local-values.py   # embeds config + writes values.local.yaml
   docker build -t flowspace-server:local .
   ```

   `values.local.yaml` is gitignored **and** `.helmignore`d (it holds real API
   keys). It sets, at minimum:

   ```yaml
   image:
     repository: flowspace-server
     tag: local
     pullPolicy: IfNotPresent
   flowjet:
     config:
       fromFiles: true
       nanoContent: |        # verbatim ~/.flowjet/config/nano.yml
         ...
       sootheContent: |      # verbatim ~/.flowjet/config/soothe.yml
         ...
       env:                  # every ${VAR} referenced by the two files
         DASHSCOPE_API_KEY: "<your-key>"
         HY_API_KEY: "<your-key>"
         # ... etc
   ```

   With `fromFiles: true` the chart mounts `nanoContent` + `sootheContent`
   verbatim into a ConfigMap and injects `config.env` into the flowjet pod via
   a Secret (`envFrom`), so the loader can expand `${VAR}` at startup. The
   ConfigMap itself holds only `${VAR}` placeholders, never real keys.
   `workspace-sync.json` stays chart-rendered (it must point at the in-cluster
   MinIO, not the `localhost` endpoint in your local config).

   You can also skip the generator and pass the contents directly:

   ```bash
   helm upgrade --install flowspace ./charts/flowspace -n flowspace \
     --create-namespace \
     --set flowjet.config.fromFiles=true \
     --set-file flowjet.config.nanoContent=~/.flowjet/config/nano.yml \
     --set-file flowjet.config.sootheContent=~/.flowjet/config/soothe.yml \
     -f ./charts/flowspace/values.local.yaml --wait
   ```

3. Install on a local cluster (e.g. colima/k3s, whose docker runtime sees the
   locally-built image):

   ```bash
   helm upgrade --install flowspace ./charts/flowspace \
     -n flowspace --create-namespace \
     -f ./charts/flowspace/values.local.yaml --wait
   ```

## Install

Build and push the server image first (the chart does not build it):

```bash
docker build -t <registry>/flowspace-server:0.1.0 .
docker push <registry>/flowspace-server:0.1.0
```

Then install with your image and production credentials. Set the flowjet LLM
provider key so agent turns can reach a model:

```bash
helm install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set image.repository=<registry>/flowspace-server \
  --set postgresql.auth.password=<strong-password> \
  --set minio.auth.rootPassword=<strong-password> \
  --set flowjet.provider.apiKey=<dashscope-api-key>
```

To use an external ACP agent instead of the bundled flowjet, disable it and
point `config.acpAgentUrl` at that agent:

```bash
  --set flowjet.enabled=false \
  --set config.acpAgentUrl=ws://my-flowjet:8618/acp
```

Expose the API (optional):

```bash
helm upgrade flowspace ./charts/flowspace \
  --set ingress.enabled=true \
  --set ingress.hosts[0].host=flowspace.example.com \
  --set ingress.hosts[0].paths[0].path=/ \
  --set ingress.hosts[0].paths[0].pathType=Prefix
```

## Enable the bundled web dashboard

The optional **lemon-slime** dashboard is a build-less SPA embedded into the
server binary via `go:embed` (no separate image, pod, ConfigMap, CDN, or
frontend toolchain). Enabling it just sets `FLOWSPACE_ENABLE_WEB=true` on the
server container; it is then served at `/` (with `/assets/*`) by the same
Service/Ingress that fronts the API. It is **disabled by default**.

```bash
# Enable on install (or an existing release) and expose it via Ingress:
helm upgrade --install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set web.enabled=true \
  --set ingress.enabled=true \
  --set ingress.hosts[0].host=flowspace.example.com \
  --set ingress.hosts[0].paths[0].path=/ \
  --set ingress.hosts[0].paths[0].pathType=Prefix
# Open http(s)://flowspace.example.com/
```

Or without Ingress, port-forward the Service and open
`http://127.0.0.1:8620/`:

```bash
kubectl -n flowspace port-forward svc/flowspace 8620:8620
```

`helm install` / `helm upgrade` NOTES print the dashboard URL whenever it is
enabled. `config.enableWeb=true` also works (kept as a backward-compatible
alias), so existing values files continue to behave the same.

> **Note:** the embedded `index.html` calls the API at `/v1`, so the dashboard
> requires `config.basePath` to stay empty (the default). A non-empty
> `config.basePath` moves the API to `<basePath>/v1` and the static dashboard
> cannot follow it without a server change. Keep `config.basePath: ""` when
> using the dashboard.

The dashboard is workspace-first: manage workspaces, browse and edit
S3-backed workspace files/folders (CRUD), and manage sessions scoped to the
active workspace, plus tasks and memory search. See the
[main README](../../README.md#kubernetes--helm) for the full feature list.

## Customizing the flowjet agent (identity & deliverables)

By default (`flowjet.config.fromFiles=false`) the chart renders the flowjet
config from values, using the same **config-driven customization** as miracloud
`agentspace` ↔ `flowjet-agentspace` — no flowjet source changes, no image
rebuild. Two layers work together:

1. **Directory adaptation (`deliverables/`)** — `flowjet.agent.rules` is
   injected as a `<HOST_RULES>` block on every system-prompt tier, telling the
   agent to save valuable final outputs directly under `deliverables/` and keep
   temporary artifacts in `working/` / `output/`. For those files to appear in
   flowspace's S3 content tree, `deliverables` must also be in
   `flowjet.watchedSubdirs` (the `FLOWJET_WORKSPACE_WATCHED_SUBDIRS` env var) —
   `DirtyTracker` only mirrors watched subdirs back to S3. Both are set by
   default; keep them in sync if you change either.
2. **Identity override** — `flowjet.agent.name` sets the assistant name, and
   `flowjet.agent.identity` renders `agent.assistant_identity` in `soothe.yml`,
   which replaces the default FlowJet persona ("explicit persona in user's
   config wins"). `vendorDenylist` lists names the assistant must never claim
   to be. Set `creator: ""` to omit the "invented by …" byline entirely.

The two config files are merged by flowjet at load time
(`FLOWJET_SERVER_BACKEND=soothe` → `from_split_yaml_files`) and **key ownership
matters**: `agent.name` / `agent.rules` are nano-owned (rendered into
`nano.yml`), while `agent.assistant_identity` is host-owned (rendered into
`soothe.yml`). `soothe.yml` is mounted in both config modes.

Override any of these in a values file or via `--set`:

```yaml
flowjet:
  agent:
    name: Acme Agent
    rules:
      - 'Save final deliverables as files directly under "deliverables/".'
      - 'Keep temporary artifacts under "working/" or "output/".'
    identity:
      creator: Acme                       # "" = no "invented by" byline
      roleDescription: an autonomous agent in Acme Workspace
      vendorDenylist: [FlowJet, Soothe, soothe-nano, Claude, ChatGPT, Gemini, Anthropic, OpenAI, Google]
  watchedSubdirs: "input,working,output,deliverables,materials"
```

> **Note:** with `flowjet.config.fromFiles=true` the chart mounts your verbatim
> local `nano.yml` / `soothe.yml` instead, so these `flowjet.agent.*` values are
> ignored — put the rules/identity directly in your local config files (and keep
> `watchedSubdirs` consistent with them). The `flowjet-server:2.3.5` image
> already supports all of the above; no Go/upstream changes are needed.

## Using external services

Disable the bundled dependencies and point at managed services:

```bash
helm install flowspace ./charts/flowspace \
  --set postgresql.enabled=false \
  --set externalDatabase.dsn="postgres://user:pass@db.example.com:5432/flowspace?sslmode=require" \
  --set minio.enabled=false \
  --set externalS3.endpoint=s3.example.com:443 \
  --set externalS3.accessKey=... \
  --set externalS3.secretKey=... \
  --set externalS3.bucket=flowspace
```

You can also supply all credentials from a pre-created Secret (must contain
keys `dsn`, `s3AccessKey`, `s3SecretKey`, `embeddingApiKey`):

```bash
--set existingSecret=my-flowspace-secret
```

## Why bucket creation is an init container

The server calls `objectstore.BucketExists` at startup and exits fatally when
the bucket is missing. A Helm post-install hook Job would run *after* the
server pods start, causing a crash-loop on a fresh install. Running bucket
creation as an init container guarantees the bucket exists before the server
process starts. Disable it with
`--set minio.createBucket.enabled=false` if you pre-provision the bucket.

## Key values

| Value | Default | Description |
|---|---|---|
| `image.repository` | `flowspace-server` | Server image |
| `image.tag` | `.Chart.AppVersion` | Server image tag |
| `service.port` | `8620` | HTTP port |
| `config.acpAgentUrl` | `ws://flowjet:8618/acp` | External ACP endpoint (ignored when `flowjet.enabled=true`) |
| `web.enabled` | `false` | Serve the bundled lemon-slime web dashboard at `/` |
| `config.enableWeb` | `false` | Backward-compatible alias for `web.enabled` |
| `config.basePath` | `""` | API path prefix; keep empty when using the dashboard |
| `flowjet.enabled` | `true` | Bundle the flowjet ACP execution plane |
| `flowjet.image.repository` | `registry.../flowjet-server` | flowjet image |
| `flowjet.image.tag` | `2.3.5` | flowjet image tag |
| `flowjet.provider.apiKey` | `""` | DashScope LLM key (or use `flowjet.existingSecret`) |
| `flowjet.existingSecret` | `""` | Pre-created Secret with `DASHSCOPE_API_KEY` |
| `flowjet.agent.name` | `Flowspace Agent` | Assistant name (`agent.name` in `nano.yml`) |
| `flowjet.agent.rules` | 3 deliverables rules | `<HOST_RULES>` behavior rules (`agent.rules` in `nano.yml`) |
| `flowjet.agent.identity` | Flowspace persona | `agent.assistant_identity` override (`soothe.yml`) |
| `flowjet.watchedSubdirs` | `input,working,output,deliverables,materials` | `FLOWJET_WORKSPACE_WATCHED_SUBDIRS` — S3-synced subdirs (must include `deliverables`) |
| `flowjet.config.fromFiles` | `false` | Mount verbatim local `nano.yml`/`soothe.yml` instead of values-rendered config |
| `postgresql.enabled` | `true` | Bundle pgvector Postgres |
| `minio.enabled` | `true` | Bundle MinIO |
| `minio.createBucket.enabled` | `true` | Create bucket via init container |
| `ingress.enabled` | `false` | Expose via Ingress |
| `autoscaling.enabled` | `false` | HPA for the server |

See [values.yaml](values.yaml) for the full list. All `FLOWSPACE_*` settings are
under `config`; use `extraEnv` for anything not exposed.

## Validate

```bash
helm lint ./charts/flowspace
helm template flowspace ./charts/flowspace
```
