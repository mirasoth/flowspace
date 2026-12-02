# flowspace

Open-source workspace server for AI agents. Files live in S3-compatible storage,
agent sessions run through an ACP agent ([flowjet](https://github.com/mirasoth/flowjet)),
and both share the same workspace file tree.

| Path | Role |
|---|---|
| [`server/`](server/) | The product: Go service with the versioned `/v1` API, generated clients, tests, Dockerfile and Helm chart. |
| [`web/`](web/) | Optional static reference UI — a client of `/v1`, not part of the API or the server. |

Workspaces, files, sessions, background tasks and vector memory are managed
through the REST API. The single source of truth is
[`server/openapi/flowspace.yaml`](server/openapi/flowspace.yaml); versioning and
compatibility rules are in [`server/docs/api-contract.md`](server/docs/api-contract.md).
Clients include the generated Go client [`server/pkg/client`](server/pkg/client)
and [`server/examples`](server/examples), but any HTTP client works.

## Reference UI

The `web/` directory is a build-less static reference UI that exercises the `/v1`
API: workspaces, sessions, files, and a chat-style agent panel.

![flowspace reference UI](web/assets/screenshot.png)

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
part of the API contract). The server serves **only the API**. To preview the
optional reference UI, serve `web/` with any static file server and point
[`web/config.js`](web/config.js) at this `/v1` root — see
[`web/README.md`](web/README.md). Cross-origin use requires an explicit
`FLOWSPACE_CORS_ALLOWED_ORIGINS` allowlist on the server.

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
and `flowspace-web`), published by the release workflow with the same
`ALIYUN_REGISTRY_USERNAME` / `ALIYUN_REGISTRY_PASSWORD` secrets as flowjet.
Override `image.repository` / `image.tag` to use your own registry.

To use your real `~/.flowjet/config` in a local cluster, see
[the chart guide](charts/flowspace/README.md#use-your-real-flowjetconfig):

```bash
python3 scripts/gen-local-values.py
docker build -t flowspace-server:local -f server/Dockerfile server
helm upgrade --install flowspace ./charts/flowspace -n flowspace \
  --create-namespace -f ./charts/flowspace/values.local.yaml --wait
```

The bundled flowjet (2.4.1) is configured through values: `flowjet.agent.*`
controls its name, rules and persona, and `flowjet.watchedSubdirs` selects the
S3-synced folders. Sandbox is on with no network isolation by default. See
[agent customization](charts/flowspace/README.md#customize-the-agent).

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
| `FLOWSPACE_OWNER` | `local` | Default owner id |
| `FLOWSPACE_BASE_PATH` | | Optional API path prefix for reverse-proxy deployments |
| `FLOWSPACE_CORS_ALLOWED_ORIGINS` | | Comma-separated browser origins allowed to call `/v1` (empty disables CORS) |
| `FLOWSPACE_HIDDEN_DIRS` | *(empty)* | Extra hidden directory names; `.workspace` and `.soothe` are always hidden |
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

## API

Versioned under `/v1` in
[`server/openapi/flowspace.yaml`](server/openapi/flowspace.yaml): workspaces,
files, sessions, tasks and memory search. Generated code is never edited by
hand; `make -C server check-api` guards drift and breaking changes.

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
