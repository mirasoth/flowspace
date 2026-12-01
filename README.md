# flowspace

Open-source workspace server for AI agents. Files live in S3-compatible storage,
agent sessions run through an ACP agent ([flowjet](https://github.com/mirasoth/flowjet)),
and both share the same workspace file tree.

- Manage workspaces, files/folders, sessions, background tasks, and vector memory
- Optional **lemon-slime web dashboard** at `/` (off by default)
- REST API documented in [`openapi/flowspace.yaml`](openapi/flowspace.yaml)

## Quick start (local binary)

Requires Go 1.25+, PostgreSQL, S3-compatible storage (e.g. MinIO), and a flowjet
agent. The bundled [Helm chart](#kubernetes--helm) installs all of these for you.

```bash
make build

export FLOWSPACE_DSN="postgres://postgres:postgres@localhost:5432/flowspace?sslmode=disable"
export FLOWSPACE_S3_ENDPOINT="127.0.0.1:9000"
export FLOWSPACE_S3_ACCESS_KEY="minioadmin"
export FLOWSPACE_S3_SECRET_KEY="minioadmin"
export FLOWSPACE_S3_BUCKET="flowspace"
export FLOWSPACE_ACP_AGENT_URL="ws://127.0.0.1:8618/acp"
export FLOWSPACE_ENABLE_WEB=true          # optional dashboard

./bin/flowspace-server
```

Open **http://127.0.0.1:8620/** (port set by `FLOWSPACE_LISTEN`, default `:8620`).
The dashboard is embedded in the binary — no frontend build, CDN, or extra
service — and is workspace-first: workspaces, S3 file/folder CRUD, sessions,
tasks, and memory search. Keep `FLOWSPACE_BASE_PATH` empty when using it.

## Kubernetes / Helm

The [chart](charts/flowspace) deploys the server, PostgreSQL (pgvector), MinIO,
and flowjet, wired together over ACP and a shared S3 tree.

```bash
# Build and push the server image, then install:
docker build -t <registry>/flowspace-server:0.1.0 . && docker push <registry>/flowspace-server:0.1.0

helm upgrade --install flowspace ./charts/flowspace \
  --namespace flowspace --create-namespace \
  --set image.repository=<registry>/flowspace-server \
  --set flowjet.provider.apiKey=<llm-api-key> \
  --set web.enabled=true --wait

# Access locally (no Ingress by default):
kubectl -n flowspace port-forward svc/flowspace 8620:8620
# open http://127.0.0.1:8620/
```

`--set web.enabled=true` turns on the embedded dashboard at `/` (also available
as the older `config.enableWeb=true`). To expose it externally, enable Ingress —
`helm` NOTES print the URL. Keep `config.basePath` empty (default).

For a **local cluster using your real `~/.flowjet/config`**, see
["Local deploy with your real `~/.flowjet/config`"](charts/flowspace/README.md#local-deploy-with-your-real-flowjetconfig):

```bash
python3 scripts/gen-local-values.py
docker build -t flowspace-server:local .
helm upgrade --install flowspace ./charts/flowspace -n flowspace \
  --create-namespace -f ./charts/flowspace/values.local.yaml --wait
```

The bundled flowjet is config-driven: `flowjet.agent.name` (assistant name),
`flowjet.agent.rules` (deliverables conventions), `flowjet.agent.identity`
(persona), and `flowjet.watchedSubdirs` (S3-synced folders) customize it without
rebuilding an image. See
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
| `FLOWSPACE_ENABLE_WEB` | `false` | Serve the web dashboard |
| `FLOWSPACE_BASE_PATH` | | API path prefix (keep empty for the dashboard) |
| `FLOWSPACE_EMBEDDING_URL` | | Embeddings URL (enables vector memory) |

Full list: [`internal/config/config.go`](internal/config/config.go) and
[`charts/flowspace/values.yaml`](charts/flowspace/values.yaml) (`config.*` and
`extraEnv`).

## Authentication

Owner is taken from the `X-Owner` header, falling back to `FLOWSPACE_OWNER`
(default `local`). This suits local and single-tenant use; for multi-tenant
isolation put a proxy in front that injects a verified `X-Owner`.

## API

Defined in [`openapi/flowspace.yaml`](openapi/flowspace.yaml). Base path `/v1`:
workspaces, files (`/files`, `/files/content`, `/files/move`, `/files/mkdir`),
sessions (`/sessions`, `.../prompt`, `.../events`, `.../cancel`, `.../reset`,
`.../messages`), tasks, and memory search.

## Development

```bash
make generate-api   # regenerate server from the OpenAPI spec
make build
make test
make check          # fmt + vet + lint + test
```

## License

MIT
