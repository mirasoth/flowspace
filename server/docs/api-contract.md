# flowspace `/v1` API contract

This document is the operator/client-facing companion to
[`openapi/flowspace.yaml`](../openapi/flowspace.yaml). **The OpenAPI document is
the single source of truth.** If this text and the spec disagree, the spec wins
and this document must be corrected.

The API is the product. [`web/`](../../web/) at the repository root is only
one show-case client; nothing in the contract depends on it, and no client may
use the UI's behavior as a substitute for the spec.

## 1. Generated artifacts

| Artifact | Producer | Rule |
|---|---|---|
| `openapi/flowspace.yaml` | humans | single source of truth |
| `internal/apigen/server.gen.go` | `make generate-api` | **never edit by hand** |
| `pkg/client/client.gen.go` | `make generate-api` | **never edit by hand** |
| `openapi/baseline/flowspace-0.1.0.yaml` | frozen at v0.1.0 | immutable compatibility baseline |

`make check-api` regenerates both artifacts and fails if the working tree
differs, then runs the offline breaking-change guard against the frozen
baseline. CI runs the same target. Regeneration is deterministic and requires
no network access.

## 2. Versioning and compatibility

- All endpoints are under `/v1`. A `/v2` is required for any breaking change;
  path and operation ids inside `/v1` are frozen.
- **Additive-only evolution inside `/v1`**: new optional request fields, new
  optional response fields, new response status codes, new enum values, and
  new operations/paths are allowed. Existing fields MUST NOT be renamed,
  retyped, made required, or given a different default. Response enums may
  gain values; clients MUST tolerate unknown values.
- Deprecation procedure: mark the operation/field `deprecated: true` in the
  spec, document the replacement, keep it functional for at least one minor
  release, and only remove it in a new major version.
- The `Error` envelope illustrates this: `code` (integer) and `message` remain
  unchanged; `error` (stable machine code) and `request_id` were added as
  **optional** fields without changing any existing consumer.
- Additive additions since the frozen baseline (all optional, no breaking
  change): `PATCH /v1/workspaces/{workspaceId}/sessions/{sessionId}`
  (`updateSession` with `SessionUpdate`, initially `name`), the optional
  `SessionPrompt.references` array (`SessionReference`, `maxItems: 16`), and
  the `session_updated` SSE event. `SessionCreate.name` remains optional: a
  default name such as `New Session` is a client convention, not a server
  requirement.   `SessionUpdate` is a partial update with **no** required fields,
  so new mutable fields can be added without a new operation. The optional
  `TurnHints.execution` object (`ExecutionHints`), the optional `plan` value
  of `TurnHints.interactionMode`, and the stricter runtime validation of the
  new fields are the same kind of additive change: no existing field is
  retyped, made required, or given a different default.
- Breaking-change guard coverage (deliberately a decidable subset, not a full
  diff engine): deleted paths, deleted operations, newly required request
  fields, removed/retyped schema properties, newly required response fields,
  and removed enum values. Documentation-only changes, additive fields, and
  new operations are allowed. Anything outside this subset requires human
  review at code-review time.

## 3. Error model

Every non-2xx JSON response uses the shared `Error` envelope:

```json
{
  "code": 404,
  "message": "not found",
  "error": "not_found",
  "request_id": "b1f0…"
}
```

- `code` — HTTP status as integer (historical field, always present today,
  retained for compatibility).
- `message` — human-readable summary. **Never parse or branch on it.**
- `error` — stable machine-readable code; optional, additive. Known values:
  `invalid_argument`, `not_found`, `conflict`, `too_many_requests`,
  `service_unavailable`, `internal`. New values may appear.
- `request_id` — opaque correlation id also written to server logs; optional.
- Internal failures (`500`) return a **generic** message. Internal error text
  (DSNs, paths, driver errors) is logged server-side only and is never echoed
  to clients.
- Any operation may fail with `500`; clients MUST tolerate undocumented 5xx
  responses using this envelope. `429` is retryable, `503` signals a missing
  backend capability (for example vector memory without an embedding provider).

Two error layers are kept separate:

1. **Request rejected** — HTTP 4xx/5xx with the envelope above.
2. **Turn terminal failure** — an `error` event inside a session/task SSE
   stream, or a persisted `error` transcript row. These are *not* HTTP status
   codes of the creation request (`POST .../prompt` returns `202` and the
   failure arrives later in the stream).

## 4. Pagination

- `listWorkspaces` accepts `limit` (default `100`, range `1..1000`) and
  `offset` (default `0`, range `0..1000000`), returning
  `{ "workspaces": [...], "total": N }`.
- Out-of-range values are **clamped**, not rejected, so a client sending an
  extreme value cannot push an unbounded query into PostgreSQL. Values below
  the minimum fall back to the default.
- Other collections (`files`, `sessions`, `tasks`, `messages`, memory search)
  currently return a complete, unpaged array. This is a v1 fact, not a promise
  of unlimited growth; adding optional paging parameters to them later is an
  additive change.
- Offset paging is positional: concurrent writes may shift items between
  pages. Clients must treat `total` as informational.

> **Recorded design conflict**: the ideal "cursor-first pagination from the
> first public version" principle is not satisfied here — `/v1` shipped with
> offset paging only. Changing that now would break clients, so the project
> contract takes precedence: cursors may only be introduced as an additive,
> optional mechanism (or in `/v2`).

## 5. Idempotency

- `POST /v1/workspaces` with a caller-chosen `id` is idempotent **per owner**:
  an existing workspace owned by the caller is returned unchanged with `200`
  (first creation returns `201`). An id owned by another principal yields `404`
  so existence is not leaked.
- Other `POST` operations (sessions, prompts, tasks, mkdir, move, memory
  search) are **not** idempotent. Retrying them repeats the action. In
  particular, do not blindly retry `POST .../prompt` — check the session state
  and the SSE stream first.
- Uploads (`PUT .../files/content`) replace the object at the path and are
  idempotent by path for identical content.
- A request-level `Idempotency-Key` is not part of v1. If introduced it MUST be
  an optional header with a documented scope (owner + endpoint), retention
  period, and same-id-different-payload conflict semantics — never a new
  required field.

## 6. Identity

The server resolves the owner from the `X-Owner` header, falling back to
`FLOWSPACE_OWNER` (default `local`). There is **no bearer token requirement** in
`/v1`; `components.securitySchemes.OwnerHeader` documents the header as an
optional owner *selector*, not a credential. The server never rejects a
request for missing credentials and performs no cryptographic verification.

For multi-tenant isolation, put an authenticating gateway in front that strips
any client-supplied `X-Owner` and injects a verified one. Every owner-scoped
resource is partitioned by the resolved owner id; `GET /v1/me` echoes it.

## 7. Deployment boundaries

- **`FLOWSPACE_BASE_PATH`**: optional mount prefix for reverse-proxy
  deployments. With `/v1/flowspace`, the API lives at
  `/v1/flowspace/v1/...`. Clients configure one base URL; the spec paths are
  relative to that prefix. The reference UI follows it via `web/config.js`.
- **CORS**: disabled by default (no `Access-Control-Allow-*` headers). Set
  `FLOWSPACE_CORS_ALLOWED_ORIGINS` to a comma-separated list of exact origins
  to enable browser access to `/v1`. Wildcards are rejected, origins are
  never reflected from the request, credentials are never combined with a
  wildcard, and only the methods/headers needed by the API are preflighted.
  Non-browser clients do not need CORS.
- **`/healthz`**: unauthenticated liveness/readiness probe registered outside
  the auth middleware. It returns `{status, version}` (or `503` with
  `{status:"degraded"}`). It is **not** a versioned API endpoint and its exact
  body is not part of this contract. `/<basePath>/healthz` is an alias for
  prefixed deployments.

## 8. Streaming (SSE)

`GET .../sessions/{id}/events` and `GET .../tasks/{id}/events` return
`text/event-stream` with `status`, `delta`, `thinking_step`, `complete`,
`error`, and `event` payloads. Session streams additionally emit
`session_updated` when a session is renamed (manual `updateSession` or the
server's agent-generated title); its payload is a JSON object with the new
`name`. Because SSE delivery is best-effort and a generated title arrives
after the terminal `complete` event, clients MUST treat
`GET .../sessions/{id}` (or `listSessions`) as authoritative and refresh it
on `complete` / `session_updated` instead of relying on the event alone.
They are long-lived streams, not JSON responses: use `EventSource` (browser)
or a streaming HTTP reader. The generated Go client models them as ordinary
HTTP responses and does not provide event decoding.

While a turn is silent (ACP dial/session load, LLM first token, long tool
calls, task queueing) the server emits an SSE **comment** line
`: keep-alive\n\n` every `FLOWSPACE_SSE_HEARTBEAT_INTERVAL` (default `10s`).
Comments carry no `id`, are not events, are never persisted or replayed, and
must be ignored by every client. They exist to keep proxies and streaming
HTTP readers from treating a healthy turn as idle — the interval must stay
below any read-idle timeout on the path. After a terminal `complete`/`error`
event the heartbeats stop, but the stream stays open until the client
disconnects (closing it server-side would trigger EventSource reconnects and
replay the last completed turn).

## 9. Clients

- **Go**: `pkg/client/client.gen.go` — generated from the same spec; see
  [`examples/client`](../examples/client) for workspace creation, file upload,
  a session prompt and an SSE subscription.
- **curl**:

  ```bash
  curl -H 'X-Owner: acme' http://127.0.0.1:8620/v1/me
  curl -H 'X-Owner: acme' -H 'Content-Type: application/json' \
    -d '{"name":"demo"}' http://127.0.0.1:8620/v1/workspaces
  curl -H 'X-Owner: acme' \
    'http://127.0.0.1:8620/v1/workspaces/ws_demo/files?path=&recursive=false'
  ```

- **Browser**: [`web/`](../../web/) — a partial, build-less reference
  consumer. Absence of a feature there says nothing about the contract.

## 10. Automated guards

`make check-api` (also run in CI) performs, offline:

1. `oapi-codegen` regeneration of server + client and a `git diff --exit-code`
   check on both generated files;
2. kin-openapi parsing/validation of the current spec and the frozen baseline
   (one legacy `$ref` property carries a sibling `description`, so validation
   allows exactly that sibling field and enforces every other rule);
3. comparison of paths, operations, required fields, property types and enum
   values against the baseline (§2 coverage);
4. route-table parity: every path/method in the spec is registered by the
   generated router, and vice versa;
5. contract tests for the error envelope, healthz independence, basePath
   mounting, CORS preflight, and pagination clamping.

Tests are pure Go with `httptest` and a fake `ServerInterface`; they need no
PostgreSQL, MinIO, or agent process.

## 11. Design-philosophy notes

A review against the seven decidable API-design principles records the
following deliberate deviations (project contract wins over generic ideals):

- **Uniform envelopes / additive evolution (P5)** and **two-layer errors
  (P6)** are adopted: one `Error` envelope, additive optional machine codes,
  and a strict separation between HTTP rejection and asynchronous turn
  failure. `details[]` is not implemented in v1; it can be added optionally.
  `SessionPrompt.references` is a new optional property, `SessionCreate.name`
  stays optional, and invalid references/names are ordinary `400` request
  rejections. Agent title generation is an internal post-turn effect: its
  failures are logged server-side and never surface as a prompt HTTP error or
  a turn terminal error. **Recorded conflict:** the ideal "open dimension /
  free tag" rule is deliberately not applied to `SessionReference.type` —
  the server must know how to resolve a reference kind, so unknown kinds fail
  loudly with `400` rather than being silently ignored; new kinds arrive as
  additive enum values without a new endpoint.
- **Bounded verbs (P2)** is respected by the session rename: it is a `PATCH`
  on the canonical session resource, not a `POST .../rename` custom action.
  The `SessionUpdate` request object is additive and has no required fields.
- **Cursor-first pagination (P3)** and **request-scoped idempotency (P4)** are
  only partially satisfied (§4, §5) because `/v1` already shipped. They are
  recorded as gaps, not retrofitted as breaking changes.
- **One operation envelope (P1)** and **projection as parameter (P7)**
  describe an end-state the current resource model does not fully implement
  (sessions and tasks are separate resources with their own event streams;
  there is no `view` parameter). Any convergence must be additive or wait for
  `/v2`.

### Hidden directories (file API)

The workspace content tree is shared with the flowjet/soothe sync engine, which
writes its commit record into a hidden directory (`.soothe/manifest.json`, or
`.workspace/manifest.json` on older builds). These are service state, not user
content. `listFiles` never lists them at any depth (including `recursive`),
`downloadFile` reports `404`, and `uploadFile` / `mkdir` / `moveFile` /
`deleteFiles` reject paths addressing them. `SessionPrompt.references` applies
the same rule.

`.workspace` and `.soothe` are built-in and cannot be un-hidden.
`FLOWSPACE_HIDDEN_DIRS` (chart: `flowjet.hiddenDirs`) adds further comma-separated
dot-prefixed directory names; malformed names (slashes, traversal, non-dot
names) are ignored. This is a server-side visibility rule, not a new request
parameter or response field, so the `/v1` request/response schemas are unchanged.

## 12. Fan-out hints (`hints.execution`)

`SessionPrompt.hints` and `TaskCreate.hints` accept an optional `execution`
object with just three knobs — the ones a caller actually reaches for. It turns
the soothe agent's explicit parallel execution into an API parameter instead of
a magic phrase in the user message. It applies to one turn; `Task.hints` is
persisted as JSON and echoed back by `GET /v1/.../tasks`, so a queued task keeps
the same envelope after a server restart.

| Field | Values | Meaning |
| --- | --- | --- |
| `fanout` | `auto` (default) / `beams` / `subagents` | Explicit parallel decomposition |
| `maxParallelSteps` | `0..64` (`0` = unlimited) | Concurrent plan steps per execute batch |
| `maxBranchRoot` | `1..50` | Maximum parallel branches from one decomposition |

1. **Prompt-text directive (effective with an unmodified soothe-backed ACP
   agent).** `fanout = "beams" | "subagents"` appends the exact phrase
   `fan out beams` / `fan out subagents` to the last human text block of the
   ACP prompt. Soothe's `WestWorldMiddleware` matches that phrase only on
   decompose step threads (inert in `plan`/`ask`, eval and goal-synthesis
   threads; it scans only the last `HumanMessage` so child threads do not
   recursively fan out). The addendum asks the planner for one subtask per
   confirmed independent area, zero dependency edges, and a STOP after
   `decompose_task`; `StepExecutor._execute_parallel_waves` then runs the
   children concurrently. Injection is idempotent: if the caller already wrote
   the phrase, flowspace does not append it again. `auto` (or omission) leaves
   decomposition to the agent's own finish-vs-split classifier.
2. **Structured envelope (contract for agents implementing it).** All three
   fields are additionally serialized, with snake_case keys, into the ACP
   `session/prompt` `_meta["flowspace"]["execution"]`. Example:
   `{"fanout": "beams", "max_parallel_steps": 6, "max_branch_root": 5}`.
   The generic ACP agent shipped today does not consume `_meta`; it flattens
   only prompt content blocks. The two numeric fields are therefore
   **advisory** until the agent bridge maps `flowspace.execution` to its
   per-turn config overlay; agents must clamp them to deployment limits.

Ranges and the `fanout` enum are enforced at runtime with `400
invalid_argument`, because the generated gin server does not validate request
bodies against the spec. Existing top-level hints (`interactionMode`,
`intentHint`, `preferredSubagent`, `intakeScope`, `responseSchema`) cover the
other common per-turn choices. Finer soothe budgets (LLM gate, tool/subagent
caps, DAG depth/steps/waves, rail and WavePlan slicing) stay in the agent's
YAML config; they are deliberately not part of the API. No `hints` field grants
filesystem, network or tool permissions: authorization remains entirely with
the agent's own sandbox.
