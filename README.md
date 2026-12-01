# flowspace

Open-source standalone workspace server for agent execution.

flowspace provides isolated cloud workspaces where files live in S3-compatible
object storage and agent sessions execute via an ACP agent ([flowjet](https://github.com/mirasoth/flowjet)).
Agent file changes are checkpointed back to the same content tree, so files
written through the API and files written by agents share one tree.

## Features

- **Workspace management** — create, list, get, update, delete workspaces
- **File operations** — list, upload, download, move, mkdir, delete files
- **Agent sessions** — create sessions, prompt agents, stream events via SSE
- **One-shot tasks** — queue background agent tasks with progress tracking
- **Vector memory** — semantic search over session transcripts (pgvector)
- **Optional web dashboard** — builtin UI for workspace/session/file management

## Quickstart

### Prerequisites

- Go 1.25+ (GOTOOLCHAIN=auto handles 1.27.1)
- PostgreSQL (with [pgvector](https://github.com/pgvector/pgvector) optional)
- S3-compatible object storage (e.g. [MinIO](https://min.io))
- [flowjet](https://github.com/mirasoth/flowjet) agent server

### Build

```bash
make build
```

### Run

```bash
export FLOWSPACE_DSN="postgres://postgres:postgres@localhost:5432/flowspace?sslmode=disable"
export FLOWSPACE_S3_ENDPOINT="127.0.0.1:9000"
export FLOWSPACE_S3_ACCESS_KEY="minioadmin"
export FLOWSPACE_S3_SECRET_KEY="minioadmin"
export FLOWSPACE_S3_BUCKET="flowspace"
export FLOWSPACE_ACP_AGENT_URL="ws://127.0.0.1:8618/acp"

# Optional: enable web dashboard
export FLOWSPACE_ENABLE_WEB=true

./bin/flowspace-server
```

The server listens on `:8620` by default.

When enabled, the web dashboard is served from `/` as a build-less,
dependency-free embedded bundle (no frontend toolchain or CDN) with a bright
lemon-slime theme. It is workspace-first: manage workspaces, browse and edit
S3-backed workspace files and folders (CRUD), and manage sessions scoped to the
active workspace, plus tasks and memory search. The dashboard stays optional
and disabled by default (`FLOWSPACE_ENABLE_WEB=false`).

### Kubernetes / Helm

For a cluster deployment, use the bundled [Helm chart](charts/flowspace). It deploys
the flowspace server together with PostgreSQL (pgvector), MinIO, a bucket-creation
step, and the **flowjet** ACP execution plane that flowspace depends on, with
options to use external managed services instead. flowspace and flowjet are
bridged over ACP and a shared S3 workspace tree:

```bash
# 1. Build and push the server image (see Dockerfile)
docker build -t <registry>/flowspace-server:0.1.0 .
docker push <registry>/flowspace-server:0.1.0

# 2. Install the chart (set the flowjet LLM key so agent turns work)
helm install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set image.repository=<registry>/flowspace-server \
  --set postgresql.auth.password=<strong-password> \
  --set minio.auth.rootPassword=<strong-password> \
  --set flowjet.provider.apiKey=<dashscope-api-key>
```

For a **local cluster deploy using your real `~/.flowjet/config`** (embedded into
a gitignored values file with all `${VAR}` placeholders filled from your shell
env — never committed or packaged), see
["Local deploy with your real `~/.flowjet/config`"](charts/flowspace/README.md#local-deploy-with-your-real-flowjetconfig):

```bash
python3 scripts/gen-local-values.py
docker build -t flowspace-server:local .
helm upgrade --install flowspace ./charts/flowspace -n flowspace \
  --create-namespace -f ./charts/flowspace/values.local.yaml --wait
```

The optional lemon-slime web dashboard is embedded in the server image, so
enabling it needs no extra resources — just add
`--set web.enabled=true` (it is served at `/` by the same Service/Ingress):

```bash
helm upgrade --install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set web.enabled=true \
  --set ingress.enabled=true \
  --set ingress.hosts[0].host=flowspace.example.com \
  --set ingress.hosts[0].paths[0].path=/ \
  --set ingress.hosts[0].paths[0].pathType=Prefix
```

Keep `config.basePath` empty (the default) when using the dashboard, since the
embedded SPA calls the API at `/v1`. See
[charts/flowspace/README.md](charts/flowspace/README.md#enable-the-bundled-web-dashboard)
for details, and that file for ingress, external-service, secret, and
autoscaling options, plus `helm lint` / `helm template` validation.

The bundled flowjet agent is **config-driven**: `flowjet.agent.name`,
`flowjet.agent.rules` (deliverables conventions), `flowjet.agent.identity`
(assistant persona), and `flowjet.watchedSubdirs` (S3-synced subdirs including
`deliverables`) let you customize the agent's identity and output directories
without rebuilding the image. See
["Customizing the flowjet agent"](charts/flowspace/README.md#customizing-the-flowjet-agent-identity--deliverables).

## Configuration

All configuration is via environment variables with the `FLOWSPACE_` prefix:

| Variable | Default | Description |
|---|---|---|
| `FLOWSPACE_LISTEN` | `:8620` | HTTP listen address |
| `FLOWSPACE_DSN` | *(required)* | PostgreSQL DSN |
| `FLOWSPACE_S3_ENDPOINT` | `127.0.0.1:9000` | S3/MinIO endpoint |
| `FLOWSPACE_S3_ACCESS_KEY` | | S3 access key |
| `FLOWSPACE_S3_SECRET_KEY` | | S3 secret key |
| `FLOWSPACE_S3_BUCKET` | `flowspace` | S3 bucket name |
| `FLOWSPACE_S3_TLS_ENABLED` | `false` | Use TLS for S3 |
| `FLOWSPACE_S3_BUCKET_LOOKUP` | `auto` | `auto`, `dns`, or `path` |
| `FLOWSPACE_ACP_AGENT_URL` | `ws://127.0.0.1:8618/acp` | ACP agent WebSocket endpoint |
| `FLOWSPACE_ACP_QUERY_TIMEOUT` | `30m` | Per-turn agent timeout |
| `FLOWSPACE_OWNER` | `local` | Default owner id |
| `FLOWSPACE_BASE_PATH` | | API mount prefix (e.g. `/v1/flowspace`) |
| `FLOWSPACE_ENABLE_WEB` | `false` | Enable builtin web dashboard |
| `FLOWSPACE_MAX_UPLOAD_BYTES` | `536870912` | Upload size cap (0 = unlimited) |
| `FLOWSPACE_TURN_LIMIT` | `64` | Max concurrent agent turns |
| `FLOWSPACE_TASK_WORKERS` | `4` | Task executor workers |
| `FLOWSPACE_TASK_SCAN_INTERVAL` | `5s` | Task queue scan interval |
| `FLOWSPACE_EMBEDDING_URL` | | OpenAI-compatible embeddings URL |
| `FLOWSPACE_EMBEDDING_API_KEY` | | Embeddings API key |
| `FLOWSPACE_EMBEDDING_MODEL` | | Embeddings model id |
| `FLOWSPACE_EMBEDDING_DIMS` | `0` | Vector dimension (0 = untyped) |

## Authentication

flowspace uses a **pluggable owner model** instead of JWT. The effective owner
is resolved from the `X-Owner` request header, falling back to the server's
configured default (`FLOWSPACE_OWNER`, default `"local"`). The `ownerId` is the
isolation key for all owner-scoped resources.

This model is suitable for local development and single-tenant deployments.
For multi-tenant isolation, place a reverse proxy or API gateway in front that
injects a verified `X-Owner` header.

## API

The API is defined in [`openapi/flowspace.yaml`](openapi/flowspace.yaml). Key
endpoints:

- `GET /v1/me` — identity
- `POST /v1/workspaces` — create workspace
- `GET /v1/workspaces` — list workspaces
- `GET/DELETE /v1/workspaces/{id}` — workspace CRUD
- `GET/DELETE /v1/workspaces/{id}/files` — file operations
- `GET/PUT /v1/workspaces/{id}/files/content` — download/upload
- `POST /v1/workspaces/{id}/files/move` — move/rename
- `POST /v1/workspaces/{id}/files/mkdir` — create directory
- `POST /v1/workspaces/{id}/sessions` — create session
- `GET /v1/workspaces/{id}/sessions` — list sessions
- `POST /v1/workspaces/{id}/sessions/{sid}/prompt` — send prompt
- `GET /v1/workspaces/{id}/sessions/{sid}/events` — SSE event stream
- `POST /v1/workspaces/{id}/sessions/{sid}/cancel` — cancel turn
- `POST /v1/workspaces/{id}/sessions/{sid}/reset` — reset session
- `GET /v1/workspaces/{id}/sessions/{sid}/messages` — transcript
- `POST /v1/workspaces/{id}/tasks` — create task
- `GET /v1/workspaces/{id}/tasks` — list tasks
- `GET /v1/workspaces/{id}/tasks/{tid}/events` — task SSE stream
- `POST /v1/workspaces/{id}/memory/search` — semantic search

## Development

```bash
make generate-api   # regenerate server from OpenAPI spec
make build          # build
make test           # run tests
make check          # fmt + vet + lint + test
```

## License

MIT
