# flowspace

[![CI](https://github.com/mirasoth/flowspace/actions/workflows/ci.yml/badge.svg)](https://github.com/mirasoth/flowspace/actions/workflows/ci.yml)

Open-source workspace server for AI agents. Files live in S3-compatible storage,
agent sessions run through an ACP agent ([flowjet](https://github.com/mirasoth/flowjet)),
and both share the same workspace file tree.

| Path | Role |
|---|---|
| [`server/`](server/) | The product: Go service with the versioned `/v1` API, generated clients, tests, Dockerfile and Helm chart. |
| [`web/`](web/) | Optional static reference UI — a client of `/v1`, not part of the API or the server. |

## Architecture

![flowspace architecture](docs/assets/architecture.png)

One Go server exposes the versioned `/v1` API (generated from the OpenAPI spec).
Workspaces, sessions, tasks and transcripts persist in PostgreSQL; file bytes
live in an S3-compatible bucket. Agent sessions are driven over ACP by flowjet,
which reads and writes the **same** S3 workspace tree — so files uploaded
through the API and files created by the agent appear together. Vector memory
(`/memory/search`) is optional and needs an OpenAI-compatible embeddings
endpoint.

## Server capabilities

- **Isolated workspaces** — each workspace owns a file tree and its sessions;
  files are organized with list / upload / download / move / mkdir, and hidden
  directories (`.workspace`, `.soothe`) never leak through the API.
- **Agent sessions** — prompts are executed by the flowjet agent over ACP, with
  a live SSE event stream, cancel / reset, transcripts, and automatic session
  titling.
- **Background tasks** — long-running work is tracked as tasks with their own
  event streams.
- **Vector memory** — pgvector-backed semantic search per workspace
  (optional; requires an embeddings endpoint).
- **Durable, boring storage** — metadata in PostgreSQL (schema auto-created at
  startup), file bytes in any S3-compatible store.
- **Pluggable identity** — owner comes from `X-Owner` (see
  [Authentication](#authentication)); multi-tenant deployments put a gateway
  in front that injects a verified header.

## API

The single source of truth is
[`server/openapi/flowspace.yaml`](server/openapi/flowspace.yaml); versioning and
compatibility rules are in [`server/docs/api-contract.md`](server/docs/api-contract.md).
Clients include the generated Go client [`server/pkg/client`](server/pkg/client)
and [`server/examples`](server/examples), but any HTTP client works. Generated
code is never edited by hand; `make -C server check-api` guards drift and
breaking changes.

| Resource | Endpoints (under `/v1`) |
|---|---|
| Identity | `GET /me` |
| Workspaces | `POST` / `GET /workspaces` · `GET` / `PATCH` / `DELETE /workspaces/{id}` |
| Files | `GET` / `DELETE /workspaces/{id}/files` · `GET` / `PUT .../files/content` · `POST .../files/move` · `POST .../files/mkdir` |
| Sessions | `POST` / `GET .../sessions` · `GET` / `PATCH` / `DELETE .../sessions/{id}` · `POST .../prompt` · `GET .../events` (SSE) · `POST .../cancel` · `POST .../reset` · `GET .../messages` |
| Tasks | `POST` / `GET .../tasks` · `GET` / `DELETE .../tasks/{id}` · `GET .../tasks/{id}/events` |
| Memory | `POST .../memory/search` |

## Quick start (local binary)

Requires Go 1.27.1+, PostgreSQL, S3-compatible storage (e.g. MinIO), and a flowjet
agent. The bundled [Helm chart](#kubernetes--helm) installs all of these for you.

```bash
make -C server build

export FLOWSPACE_DSN="postgres://postgres:postgres@localhost:5432/flowspace?sslmode=disable"
export FLOWSPACE_S3_ENDPOINT="127.0.0.1:9000"
export FLOWSPACE_S3_ACCESS_KEY="minioadmin"
export FLOWSPACE_S3_SECRET_KEY="minioadmin"
export FLOWSPACE_S3_BUCKET="flowspace"
export FLOWSPACE_ACP_AGENT_URL="ws://127.0.0.1:8618/acp"

./server/bin/flowspace-server
```

The API is at **http://127.0.0.1:8620/v1** (`/healthz` is the liveness probe, not
part of the API contract). The server serves **only the API**.

## Kubernetes / Helm

The [chart](charts/flowspace) deploys the server, PostgreSQL (pgvector), MinIO
and flowjet over a shared S3 tree. See the [chart README](charts/flowspace/README.md)
for all options; the `web/` directory is not part of the chart.

```bash
helm upgrade --install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set flowjet.provider.apiKey=<llm-api-key> --wait

# Access locally (no Ingress by default):
kubectl -n flowspace port-forward svc/flowspace 8620:8620
curl http://127.0.0.1:8620/healthz
```

Images default to Aliyun ACR (`registry.cn-hangzhou.aliyuncs.com/lacogito/flowspace-server`
and `flowspace-web`), published by the release workflow on `v*` tags (or a
manual `workflow_dispatch`) with the same `ALIYUN_REGISTRY_USERNAME` /
`ALIYUN_REGISTRY_PASSWORD` secrets as flowjet. A normal push to `main` runs CI
only — it does not publish images.
Override `image.repository` / `image.tag` to use your own registry.

To use your real `~/.flowjet/config` in a local cluster, see
[the chart guide](charts/flowspace/README.md#use-your-real-flowjetconfig):

```bash
python3 scripts/gen-local-values.py
docker build -t flowspace-server:local -f server/Dockerfile server
helm upgrade --install flowspace ./charts/flowspace -n flowspace \
  --create-namespace -f ./charts/flowspace/values.local.yaml --wait
```

The bundled flowjet (2.5.5) is configured through values: `flowjet.agent.*`
controls its name, rules and persona, and `flowjet.watchedSubdirs` selects the
S3-synced folders. Its agent state (checkpointer, metadata, memory and vectors)
uses PostgreSQL/pgvector by default, in dedicated databases on the same
instance as the flowspace server. Sandbox is on with no network isolation by
default. See [agent customization](charts/flowspace/README.md#customize-the-agent)
and [agent state](charts/flowspace/README.md#agent-state-postgresql).

## Configuration

All settings are `FLOWSPACE_*` environment variables. Common ones:

| Variable | Default | Description |
|---|---|---|
| `FLOWSPACE_LISTEN` | `:8620` | HTTP listen address |
| `FLOWSPACE_DSN` | *(required)* | PostgreSQL DSN |
| `FLOWSPACE_S3_ENDPOINT` | `127.0.0.1:9000` | S3/MinIO endpoint |
| `FLOWSPACE_S3_ACCESS_KEY` / `FLOWSPACE_S3_SECRET_KEY` | | S3 credentials |
| `FLOWSPACE_S3_BUCKET` | `flowspace` | S3 bucket |
| `FLOWSPACE_ACP_AGENT_URL` | `ws://127.0.0.1:8618/acp` | ACP agent endpoint |
| `FLOWSPACE_ACP_QUERY_TIMEOUT` | `30m` | Per-turn agent budget |
| `FLOWSPACE_ACP_IDLE_TIMEOUT` | `30m` | ACP WebSocket silence budget; defaults to the query timeout and is never allowed to be shorter (see [RFC-001](.platonic/specs/RFC-001-acp-silence-budget.md)) |
| `FLOWSPACE_OWNER` | `local` | Default owner id |
| `FLOWSPACE_BASE_PATH` | | Optional API path prefix for reverse-proxy deployments |
| `FLOWSPACE_CORS_ALLOWED_ORIGINS` | | Comma-separated browser origins allowed to call `/v1` (empty disables CORS) |
| `FLOWSPACE_HIDDEN_DIRS` | *(empty)* | Extra hidden directory names; `.workspace` and `.soothe` are always hidden |
| `FLOWSPACE_SSE_HEARTBEAT_INTERVAL` | `10s` | Comment heartbeat on silent `/events` streams; keep below client read-idle timeouts |
| `FLOWSPACE_SSE_REPLAY_LIMIT` | `256` | Frames retained per stream for `Last-Event-ID` reconnect replay; non-positive disables |
| `FLOWSPACE_EMBEDDING_URL` | | Embeddings URL (enables vector memory) |

Full list: [`server/internal/config/config.go`](server/internal/config/config.go)
and [`charts/flowspace/values.yaml`](charts/flowspace/values.yaml)
(`config.*` and `extraEnv`).

## Authentication

Owner is taken from the `X-Owner` header, falling back to `FLOWSPACE_OWNER`
(default `local`). This suits local and single-tenant use; for multi-tenant
isolation put a proxy in front that injects a verified `X-Owner`. The server
itself does not issue or verify bearer tokens — see the
[API contract](server/docs/api-contract.md#identity).

## Reference UI

`web/` is a build-less static reference UI — a client of `/v1`, not part of the
API or the server. It exercises workspaces, sessions, files and a chat-style
agent panel. Serve `web/` with any static file server and point
[`web/config.js`](web/config.js) at the `/v1` root — see
[`web/README.md`](web/README.md). Cross-origin use requires an explicit
`FLOWSPACE_CORS_ALLOWED_ORIGINS` allowlist on the server.

![flowspace reference UI](web/assets/screenshot.png)

## Development

All Go tooling runs from `server/` (the Go module root):

```bash
make -C server generate-api   # regenerate server + Go client from the OpenAPI spec
make -C server check-api      # generation drift + breaking-change guard
make -C server build
make -C server test
make -C server check          # fmt + vet + lint + unit/contract tests
```

## License

MIT
