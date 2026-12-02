# flowspace web — reference implementation

This directory is a **show-case reference client**, not the product and not the
API contract. The stable, general-purpose surface is the versioned `/v1` REST
API defined in [`server/openapi/flowspace.yaml`](../server/openapi/flowspace.yaml)
and documented in [`server/docs/api-contract.md`](../server/docs/api-contract.md).
The server does not embed, serve, or depend on anything here; you can delete or
replace this directory without changing the backend.

## What it is

- A build-less, dependency-free static SPA (plain HTML / JS / CSS).
- A **partial** consumer of `/v1`: workspaces, files, sessions, tasks, memory
  search. It deliberately does not implement every endpoint or every error
  state. New API capabilities are not gated on this UI.
- One more client among many — see also the generated Go client in
  [`server/pkg/client`](../server/pkg/client) and the
  [`server/examples`](../server/examples) snippets.

## Layout and URL contract

```
web/
├── index.html          # dashboard page root
├── api-references.html # /v1 API reference page (linked from the top-right)
├── config.js           # optional API base override (see below)
└── assets/             # app.js, style.css, favicon/, logos/
```

`index.html` references assets with root-absolute `/assets/...` URLs, so the
**whole `web/` directory must be the static server's document root** (serving it
from a sub-path will 404 the assets).

The **API References** link in the dashboard's top-right corner opens
`api-references.html`: a build-less, filterable catalog of the `/v1` operations
and schemas, with curl examples driven by the same `config.js` API base. Its
inline endpoint snapshot mirrors [`server/openapi/flowspace.yaml`](../server/openapi/flowspace.yaml);
the YAML remains the single source of truth and should be the reference whenever
the two drift.

## Point it at any backend

Edit [`config.js`](config.js):

```js
window.FLOWSPACE_API_BASE = 'http://127.0.0.1:8620/v1';
```

Resolution order is `window.FLOWSPACE_API_BASE` → `<body data-api-base>` →
`/v1`. Use an absolute URL (including the `/v1` suffix) when:

- the UI is served from a different origin than the API, or
- the API is mounted under `FLOWSPACE_BASE_PATH`, e.g.
  `https://example.com/v1/flowspace/v1`.

For cross-origin use, list the page's origin on the server:

```bash
export FLOWSPACE_CORS_ALLOWED_ORIGINS='http://127.0.0.1:8080'
# Helm: --set config.corsAllowedOrigins=http://127.0.0.1:8080
```

CORS is off by default and only ever applies to `/v1`; the allowlist is exact
(no wildcards). Non-browser clients do not need CORS at all.

## Starting a conversation

- With a workspace but no sessions, the conversation pane shows a welcome
  state with an active composer — like a chat app's fresh start. Sending the
  first message creates the session automatically.
- New sessions are named `New Session` (no name prompt). After the first
  completed turn the server asks the agent for a short title and renames the
  session once; a manual **Rename session** (conversation ⋯ menu, via
  `PATCH .../sessions/{id}`) is never overwritten.
- Type `@` in the composer (or click the `@` button) to search workspace
  files. Arrow keys move, Enter/Tab selects, Esc closes. Selected files appear
  as removable chips and are sent as structured `references` on
  `POST .../prompt`; the server renders them into the agent's prompt and ACP
  `_meta`. At most 16 references per message. Engine-private directories
  (`.workspace/`, `.soothe/`, plus `FLOWSPACE_HIDDEN_DIRS`) are hidden by the
  server and filtered here too.
- The paperclip button still uploads files into the workspace file tree (the
  Files tab); that path is unchanged. Uploads and file changes invalidate the
  `@` index automatically.

## Local preview

No npm, bundler, or CDN is involved:

```bash
python3 -m http.server 8080 --directory web
# open http://127.0.0.1:8080/
```

Start the server separately (see the [main README](../README.md)) and set
`config.js` to its `/v1` root. If you serve the UI from the same origin as the
API (e.g. behind a reverse proxy that also serves `/assets/`), leaving
`FLOWSPACE_API_BASE` empty works unchanged.

## Identity

The server resolves the owner from the `X-Owner` header, falling back to
`FLOWSPACE_OWNER`. This UI sends no authentication headers; for multi-tenant
deployments put a gateway in front that injects a verified `X-Owner`. See the
[API contract](../server/docs/api-contract.md#identity) for details.
