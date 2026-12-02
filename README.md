# flowspace

Open-source workspace server for AI agents. Files live in S3-compatible storage,
agent sessions run through an ACP agent ([flowjet](https://github.com/mirasoth/flowjet)),
and both share the same workspace file tree.

**The repository has two independent sides:**

| Path | Role |
|---|---|
| [`server/`](server/) | The product: a self-contained Go service with the versioned `/v1` OpenAPI contract, generated server/client code, contract tests, docs, Dockerfile, Makefile and Helm chart. |
| [`web/`](web/) | An optional, build-less static **reference UI** — a show-case client of `/v1`. It is not the contract, is not embedded in the server, and can be replaced or deleted without touching the backend. |

- Manage workspaces, files/folders, sessions, background tasks, and vector memory
- The stable surface is the REST API: [`server/openapi/flowspace.yaml`](server/openapi/flowspace.yaml) is the single source of truth; versioning, compatibility rules, error semantics and client guidance live in [`server/docs/api-contract.md`](server/docs/api-contract.md)
- Consumers: generated Go client [`server/pkg/client`](server/pkg/client), [`server/examples`](server/examples), and the `web/` reference UI — any other client is equally valid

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

The [chart](charts/flowspace) deploys the server, PostgreSQL (pgvector),
MinIO, and flowjet, wired together over ACP and a shared S3 tree. It serves the
API only; the `web/` directory is not part of the chart.

```bash
# Build and push the server image (context is server/), then install:
docker build -t <registry>/flowspace-server:0.1.0 -f server/Dockerfile server && docker push <registry>/flowspace-server:0.1.0

helm upgrade --install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set image.repository=<registry>/flowspace-server \
  --set flowjet.provider.apiKey=<llm-api-key> --wait

# Access locally (no Ingress by default):
kubectl -n flowspace port-forward svc/flowspace 8620:8620
curl http://127.0.0.1:8620/healthz
```

For a **local cluster using your real `~/.flowjet/config`**, see
["Local deploy with your real `~/.flowjet/config`"](charts/flowspace/README.md#local-deploy-with-your-real-flowjetconfig):

```bash
python3 scripts/gen-local-values.py
docker build -t flowspace-server:local -f server/Dockerfile server
helm upgrade --install flowspace ./charts/flowspace -n flowspace \
  --create-namespace -f ./charts/flowspace/values.local.yaml --wait
```

The bundled flowjet is config-driven: `flowjet.agent.name` (assistant name),
`flowjet.agent.rules` (deliverables conventions), `flowjet.agent.identity`
(persona), and `flowjet.watchedSubdirs` (S3-synced folders) customize it without
rebuilding an image. **Sandbox on, egress unrestricted by default**:
`security.sandbox.enabled: true`, no `security.sandbox.network` policy,
`landlock` tier, no NetworkPolicy; see
["Customizing the flowjet agent"](charts/flowspace/README.md#customizing-the-flowjet-agent).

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

Defined in [`server/openapi/flowspace.yaml`](server/openapi/flowspace.yaml),
versioned under `/v1`: workspaces, files (`/files`, `/files/content`,
`/files/move`, `/files/mkdir`), sessions (`/sessions`, `.../prompt`,
`.../events`, `.../cancel`, `.../reset`, `.../messages`), tasks, and memory
search. Generated code is never edited by hand; `make -C server check-api`
guards generated-code drift and breaking contract changes.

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
