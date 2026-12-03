# External Identity Integration — Design Draft

- **Date**: 2026-12-02
- **Revised**: 2026-12-03 — flowjet's role corrected after codebase verification (§3.2); trust-model decision recorded (§0)
- **Status**: Draft (pending user approval)
- **Scope**: flowspace server (`server/`) — authentication boundary only
- **Mode**: BRAINSTORM output, pre-RFC

## 0. Decision Log

- **2026-12-03 — Trust model: token overrides (user decision, recorded)**.
  The effective owner id resolves in this strict order:

  1. **Valid bearer token present** → owner = the token's subject (the
     configured claim, default `sub`). `X-Owner` is **ignored** whenever a
     token is present.
  2. **No token** → `X-Owner` header (trusted as-is, exactly as today).
  3. **No `X-Owner`** → `FLOWSPACE_OWNER` env var.
  4. **Nothing set** → `local` (existing default).

  Consequences for this draft:

  - The exclusive `FLOWSPACE_AUTH_MODE=owner|token` switch proposed in §6.2
    is **superseded**: the token layer is *layered on top of* the owner
    path, not a replacement for it. Token verification coexists with the
    X-Owner fallback chain.
  - Behavior when a *presented* token fails verification (401 vs fallback),
    the activation mechanism, and strictness options remain open — tracked
    in §8 (items 1–2) and being settled via design gates.

## 1. Problem Statement

An external identity service (deployed separately from flowspace) authenticates
users and issues tokens. Requests reach flowspace carrying that token, and
flowspace must resolve the caller's identity from it — with **minimal
development**, since flowspace is a downstream service, not an identity
provider. flowspace must NOT deploy or own any identity functionality.

**Clarification (2026-12-03, verified against the flowjet codebase)**: flowjet
is *not* that identity service. flowjet is flowspace's **ACP agent backend**
(`FLOWSPACE_ACP_AGENT_URL` → flowjet's `/acp` WebSocket) — a downstream compute
service. It provides no API-level client identity: no JWT issuance, no JWKS
endpoint, no user store. Its only auth surface is an optional static shared
`FLOWJET_API_KEY` on the OpenAI-compatible routes (and its `/acp` WebSocket is
unauthenticated even when that key is set). "Identity" in flowjet refers to the
*agent's persona* — the `<ASSISTANT_IDENTITY>` system-prompt block — not client
identity. Evidence in §3.2.

Today, flowspace's auth model (`server/internal/auth/auth.go`) is a
**pluggable owner model**: every request resolves to an owner id from the
`X-Owner` header (trusted as-is), falling back to `FLOWSPACE_OWNER` (default
`local`). The docs explicitly say "deploy a gateway that authenticates the
caller and injects a verified `X-Owner`" — but there is no verification of
anything, and no token handling at all.

**Goal**: when an upstream identity service sends a request with a token,
flowspace identifies the user from that token and scopes all
owner-partitioned resources (workspaces, sessions, tasks, memory) to that user
— without flowspace growing user management, login flows, or token issuance.

> **flowjet is out of scope for token issuance.** The identity service will be
> a dedicated IdP (Keycloak, Auth0, Dex, or a custom service — any JWT issuer
> with a JWKS endpoint). flowjet, as the ACP agent backend, consumes verified
> identity downstream: it receives agent-session work from flowspace over its
> unauthenticated `/acp` WebSocket and never sees user tokens.

## 2. Non-Goals

- No identity provider features in flowspace: no login UI, no token issuance,
  no user CRUD, no password/credential storage, no user sessions.
- No change to the owner-partitioned data model (owner_id in PostgreSQL, S3
  trees) — identity resolution feeds the existing owner id.
- No multi-factor, social login, or identity federation features.
- No changes to the ACP agent (flowjet) protocol — flowjet stays a downstream
  compute service with no identity role.

## 3. Design Constraints

1. **Downstream-service constraint** (from the user): flowspace must not
   deploy/own identity; it only *consumes* verified identity from the token.
2. **Minimal development**: the design must maximize reuse of the existing
   owner-resolution seam (`OwnerResolver` → `auth.Middleware` → `OwnerID(c)`).
3. **No breaking API change**: `/v1` contract evolves additively; existing
   clients (X-Owner path, local dev) keep working.
4. **Spec-driven**: the OpenAPI spec is the single source of truth
   (`make check-api` guards drift + breaking changes); any header/scheme
   change must flow through the spec first.
5. **Browsers use `EventSource`** for SSE — a design requiring auth headers on
   GET requests would break the reference UI's SSE streams.

## 3.1 Key Facts from Codebase Analysis

| Fact | Location | Implication |
|------|----------|-------------|
| Owner resolution is a single seam: `OwnerResolver.Resolve` | `server/internal/auth/auth.go:54` | One insertion point for token→owner mapping |
| Middleware never rejects requests | `auth.go:64-76` | Token auth becomes a new middleware *mode*, not a rewrite |
| All resources partition by `owner_id` | `server/internal/store/store.go` | Identity = owner id; no data model change |
| `GET /v1/me` echoes resolved identity | `server/server.go:77` | Natural place to verify token→owner mapping end-to-end |
| CORS allowlist: `Content-Type, X-Owner, X-Request-Id` | `api/middleware.go:21` | `Authorization` must be added for browser clients |
| OpenAPI: `OwnerHeader` scheme (apiKey, "NOT a credential") | `openapi/flowspace.yaml:570-584` | New `BearerAuth`-style scheme needed, additive |
| Baseline spec has legacy `BearerAuth` (describes X-Owner!) | `openapi/baseline/flowspace-0.1.0.yaml:516` | Historical quirk; new scheme must not collide with that name |
| Helm chart has `config.owner` + `extraEnv` | `charts/flowspace/values.yaml` | Deployment wiring exists for new env vars |
| `web/` reference UI uses `EventSource` (no headers possible) | `web/assets/app.js:1226` | SSE auth cannot rely on `Authorization` header |

## 3.2 flowjet Verification (2026-12-03) — Not an Identity Service

Claims verified directly against `../flowjet` (commit at analysis time):

| Claim | Evidence | Implication for this design |
|-------|----------|------------------------------|
| flowjet issues no tokens for API identity | `grep -r 'jwt\|JWKS' src/` → zero matches; `server/http/auth.py` is the only auth code | flowjet cannot be the JWKS/JWT issuer this design consumes |
| Only auth = optional static shared API key | `server/http/auth.py:13-39` — `require_api_key` compares `Authorization: Bearer <key>` against a single `FLOWJET_API_KEY` secret via `hmac.compare_digest`; no user distinction | A shared secret identifies the *deployment*, not the *caller* — cannot map to owner ids |
| `/acp` WebSocket is unauthenticated | `server/http/app.py:151-162` — auth dependency wired only into the OpenAI-compat router; `acp/routes.py` has no auth | flowjet trusts its network for ACP; flowspace's `acp/transport.go:122` dials `ws://…:8618/acp` with no credentials |
| "Identity" in flowjet = agent persona | `core/identity.py` — installs the `<ASSISTANT_IDENTITY>` system-prompt fragment ("You are {assistant_name}, a coding agent") | The word "identity" in flowjet docs/code refers to agent persona, not client identity — confirms the user's correction |
| flowjet is flowspace's downstream | flowspace `config/env.go:97` — `FLOWSPACE_ACP_AGENT_URL` defaults to `ws://127.0.0.1:8618/acp` (flowjet's port); `acp/client.go` drives agent sessions through it | flowjet sits *behind* flowspace; identity must be introduced at flowspace's edge, not by flowjet |
| No flowspace references inside flowjet | `grep -r 'flowspace' src/ docs/` → zero matches | No existing coupling to unwind; the integration direction is one-way |

**Conclusion**: the external identity service must be a dedicated IdP (or a
future capability added to flowjet out-of-band). This design treats the IdP as
an abstract JWT+JWKS provider; flowjet keeps its role as the ACP agent
backend. If flowjet later grows token issuance, it can slot into the same
interface — but nothing in this design depends on that.

## 4. Approaches Considered

### Approach A — Gateway-injected verified header (zero code, deployment-only)

Keep flowspace exactly as-is. A gateway (reverse proxy) sits in front: it
terminates the caller's token against the external identity service, verifies
it, strips any client-supplied `X-Owner`, and injects
`X-Owner: <verified-user-id>` before proxying to flowspace.

- **Pros**: zero flowspace development (satisfies "without more development"
  literally); already the documented deployment pattern; no API change.
- **Cons**: flowspace itself remains unauthenticated — anyone reaching the
  service port directly can forge `X-Owner` and read any tenant's data. Trust
  is entirely in network topology (Kubernetes network policy / private subnet).
  This is the status quo, just formalized.

### Approach B — Token verification middleware in flowspace (recommended)

Add an optional **token-auth mode** to flowspace: when configured with the
identity service's verification parameters, an `Authorization: Bearer <token>`
middleware validates the token and derives the owner id.

Two verification styles, chosen by config:

- **B1. Local verification (JWT with shared signing key / JWKS)** — flowspace
  fetches the identity service's public keys (JWKS URL) or uses a shared
  secret, verifies the JWT signature + expiry locally, and maps a claim
  (configurable, e.g. `sub` or `owner`) to the owner id. No per-request call
  to the identity service.
- **B2. Introspection (call the identity service per request)** — flowspace
  calls the identity service's `/introspect`-style endpoint with the token,
  gets back the authenticated user id. Works for opaque tokens; adds a
  network hop + latency per request, and makes the identity service a
  hard runtime dependency.

- **Pros**: flowspace is self-securing — direct hits on the service port are
  rejected with `401` unless a valid token is present; the owner comes from a
  cryptographically verified claim, not a forgeable header; works with any
  conforming identity service.
- **Cons**: real (but small, contained) development: one middleware, config
  plumbing, tests. B1 requires JWT-format tokens; B2 adds per-request latency
  and a runtime dependency on the identity service.

### Approach C — Full OAuth2/OIDC client (Authorization Code flow, flowspace as RP)

flowspace implements the complete OIDC role: discovery, client registration,
redirect flows, code exchange, refresh tokens, session cookies.

- **Pros**: browsers get a first-class login experience without any gateway.
- **Cons**: directly violates the user's constraint — flowspace would own
  login/redirect/refresh machinery (identity work), and the stated model is
  "the external service issues tokens and sends requests with them" (a
  machine-to-machine / gateway pattern, not a browser-redirect pattern).
  Rejected.

## 5. Recommended Approach

**Approach B, style B1 (JWT verification with JWKS), with A as the documented
fallback for deployments that prefer a gateway.**

Rationale:

1. **Minimal development**: one new middleware file + config + tests. The
   existing `OwnerResolver` seam and the entire owner-partitioned data model
   are reused untouched. The change is additive and off by default.
2. **Correct trust boundary**: the user's phrase "use the token to identify
   users" implies flowspace should *verify* identity, not trust a header.
   B1 does exactly that, locally, without per-request calls to the identity
   service (flowspace stays a pure downstream service — it only needs the
   identity service's *public keys*, not its availability).
3. **Standard & interoperable**: JWKS is the universal JWT verification
   interface (Keycloak, Auth0, Ory, Dex, custom services all expose it).
   flowspace doesn't care *who* issues tokens, only that they're signed by a
   key it can fetch.
4. **SSE-safe**: `Authorization` headers work with `fetch`/plain HTTP
   clients. The reference UI's `EventSource` SSE streams cannot send headers,
   so in token mode they run behind the gateway (or a future one-time
   stream-ticket mechanism — deferred, see Open Questions).

## 6. Design

### 6.1 Architecture

```
                ┌────────────────────────────┐
                │  External identity svc     │
                │  (Keycloak / Auth0 / …)    │
                │  issues JWTs, publishes    │
                │  JWKS at /.well-known/…    │
                └─────────────┬──────────────┘
                              │ JWKS fetch (startup + refresh)
                              ▼
┌──────────┐ Bearer token ┌──────────────────────────────┐
│  Client  │ ───────────► │  flowspace server             │
│ (or gw)  │              │  ┌──────────────────────────┐ │
└──────────┘              │  │ auth middleware          │ │
                          │  │  mode=token (opt-in):    │ │
                          │  │   verify JWT (JWKS)      │ │
                          │  │   owner = claim (sub)    │ │
                          │  │  mode=owner (default):   │ │
                          │  │   X-Owner / FLOWSPACE_   │ │
                          │  │   OWNER (unchanged)      │ │
                          │  └──────────────────────────┘ │
                          │  owner-scoped handlers        │
                          └──────────────┬───────────────┘
                                         │ ACP WebSocket (no token;
                                         │ network-trusted)
                                         ▼
                          ┌──────────────────────────────┐
                          │  flowjet (ACP agent backend) │
                          │  agent compute, no identity  │
                          │  role (see §3.2)             │
                          └──────────────────────────────┘
```

### 6.2 Components & Changes

**New: `server/internal/auth/token.go`** — token verification middleware.

- `TokenAuthConfig{JWKSURL, Claim, Issuer, Audience, JWKSRefresh}` (all
  optional except `JWKSURL`; `Claim` defaults to `sub`; `Issuer`/`Audience`
  validated when set; `JWKSRefresh` defaults to `12h`).
- `TokenMiddleware(cfg TokenAuthConfig) gin.HandlerFunc`:
  - Extracts `Authorization: Bearer <token>`; missing/invalid → `401` with
    the standard `Error` envelope (via `api.RespondError`), never `500`.
  - Verifies signature (JWKS, cached with background refresh), `exp`/`nbf`,
    optional `iss`/`aud`.
  - Sets `OwnerIDKey` = claim value (sanitized: trimmed, non-empty, ≤128
    chars, same charset as `sanitizeRequestID`), `KindKey` = `KindUser`.
    v1 keeps it simple: always `KindUser`; mapping service principals is
    deferred (see Open Questions).
- **JWT library**: use a maintained, focused library (e.g.
  `github.com/golang-jwt/jwt/v5` + `github.com/MicahParks/keyfunc` for JWKS
  handling) — no hand-rolled crypto.

**Changed: `server/internal/auth/auth.go`** — extract an interface so both
modes share the seam:

```go
type PrincipalResolver interface {
    Resolve(c *gin.Context) (ownerID string, kind PrincipalKind, ok bool)
}
```

`OwnerResolver` implements it (existing behavior, always `ok=true`);
`TokenMiddleware` adapts the JWKS-backed verifier to the same interface.
`Middleware(resolver)` aborts with `401` when `ok` is false (only the token
mode ever returns false); the owner mode behaves exactly as today.

**Changed: `server/internal/config/env.go` + `config.go`** — new env vars:

| Variable | Kind | Default | Purpose |
|----------|------|---------|---------|
| `FLOWSPACE_AUTH_MODE` | enum | `owner` | `owner` (X-Owner, today's behavior) or `token`; `token` requires `FLOWSPACE_AUTH_JWKS_URL` |
| `FLOWSPACE_AUTH_JWKS_URL` | url | "" | identity service's JWKS endpoint; read **only** when mode=token |
| `FLOWSPACE_AUTH_CLAIM` | string | `sub` | JWT claim mapped to the owner id |
| `FLOWSPACE_AUTH_ISSUER` | string | "" | optional expected `iss` |
| `FLOWSPACE_AUTH_AUDIENCE` | string | "" | optional expected `aud` |
| `FLOWSPACE_AUTH_JWKS_REFRESH` | duration | `12h` | JWKS cache refresh interval |

Rules kept: `FLOWSPACE_` namespace, durations without unit-suffix in name,
enum documented in the `Vars` table. Startup fails fast when
`AUTH_MODE=token` but `JWKS_URL` is empty (config validation, not runtime
surprise).

**Changed: `server/internal/api/routes.go`** — `Options` gains
`AuthMode` + `TokenConfig`; `NewRouter` picks the middleware:

```go
switch opts.AuthMode {
case AuthModeToken:
    router.Use(auth.TokenMiddleware(opts.TokenConfig))
default:
    router.Use(auth.Middleware(auth.NewOwnerResolver(opts.Owner)))
}
```

`/healthz` stays unauthenticated (registered before auth middleware —
unchanged).

**Changed: `server/internal/api/middleware.go`** — CORS `allowedHeaders` adds
`Authorization` (needed for browser clients sending tokens cross-origin).

**Changed: `server/cmd/flowspace-server/main.go`** — wire config → router
options; log the auth mode at startup (`[flowspace] token auth enabled
(jwks=…, claim=sub)`), replacing/complementing the current owner-model log
line.

**Changed: `server/openapi/flowspace.yaml`** — additive spec evolution:

- New `components.securitySchemes.BearerTokenAuth` (type: http, scheme:
  bearer) documenting: token issued by the external identity service; owner
  id derived from the configured claim; only enforced when the server runs
  in token mode.
- Keep `OwnerHeader` scheme as-is (owner mode stays the documented default).
- Global `security:` stays unset (both modes remain optional per deployment).
- `GET /v1/me` description updated: the echoed `ownerId` is the verified
  identity in token mode.
- `401` response documented on all operations (conditional on token mode) —
  additive, non-breaking; `make check-api` must pass with baseline diff
  showing only additions.

**Changed: `charts/flowspace/values.yaml` + chart templates** — `config.auth`
block (`mode`, `jwksUrl`, `claim`, `issuer`, `audience`) mirroring the env
vars; README row. The chart stays identity-service-agnostic (no bundled IdP).

**Unchanged**: store layer, object store, session manager, service facade,
generated clients (client regeneration is additive — new optional security
scheme only), web UI (works in both modes; in token mode the gateway or a
token-injecting static server fronts it).

### 6.3 Data Flow (token mode, happy path)

1. Client obtains a JWT from the external identity service (out of scope).
2. Client calls `GET /v1/me` with `Authorization: Bearer <jwt>`.
3. `TokenMiddleware` extracts the token, verifies it against cached JWKS
   (signature, `exp`, `nbf`, optional `iss`/`aud`), extracts the configured
   claim (`sub` by default).
4. Middleware sets `OwnerIDKey`/`KindKey` on the gin context; handlers and
   the store proceed exactly as today — `CreateWorkspace(ctx, ownerID, …)`,
   S3 trees under `workspaces/<wsId>/`, all partitioned by the verified
   owner id.
5. `GET /v1/me` responds `{ownerId: "<sub>", kind: "user"}` — the client's
   verification beacon.

Failure paths: missing header → `401 "missing bearer token"`; malformed/expired/
bad-signature → `401 "invalid token"`; claim empty after sanitization → `401
"invalid token"` (no detail leakage — same generic message, logged server-side
with request id).

### 6.4 Error Handling

- All auth failures → `401` via the single JSON error exit
  (`api.RespondError`), consistent envelope `{error: {code, message,
  request_id}}`.
- JWKS unreachable at startup → server **fails to start** (fail fast; a
  downstream service must not run with an unresolvable trust anchor).
- JWKS unreachable during background refresh → keep serving with the cached
  key set; log at warn; tokens signed by *new* keys fail `401` until refresh
  succeeds (standard JWKS rotation behavior).
- Token verification errors are logged (with request id) but never echoed in
  detail to the client (no oracle for token forgery attempts).

### 6.5 Testing

- **Unit** (`server/internal/auth/token_test.go`): token extraction
  (missing/malformed header forms), claim mapping, sanitization rules,
  401-vs-pass-through behavior per mode, `iss`/`aud` checks.
- **JWKS harness**: `httptest` server serving a rotating key set; verify
  refresh picks up new keys and old-key tokens fail after rotation.
- **Contract** (`server/internal/api/contract_test.go`): router in token
  mode — `/v1/me` returns 401 without token, 200 with a valid test-signed
  JWT; owner-mode regression (existing tests unchanged and passing).
- **Integration** (existing suite, env-gated): full round-trip with a
  `httptest` JWKS + signed tokens against a real store.
- **OpenAPI guard**: `make check-api` green — baseline diff additions only
  (new optional scheme, new 401 responses, description updates).

### 6.6 Deployment Notes

- **Identity service wiring**: point
  `FLOWSPACE_AUTH_JWKS_URL` at the identity service's JWKS endpoint,
  `FLOWSPACE_AUTH_CLAIM` at the user-id claim it puts in tokens. (Not flowjet
  — it publishes no JWKS and issues no user tokens; see §3.2. If flowjet
  grows token issuance later, it slots into the same env vars.)
- **Gateway fallback (Approach A)**: deployments that keep flowspace fully
  network-isolated can stay in owner mode and let the gateway inject
  `X-Owner` — both patterns remain first-class and documented.
- **Browser/SSE**: `fetch`-based calls attach `Authorization` naturally
  (CORS allowlist updated). `EventSource` cannot send headers — the reference
  UI's SSE streams should run behind the gateway in token mode, or the UI
  host injects the token via query param (rejected for v1: tokens in URLs
  leak into logs — see Open Questions).

## 7. Risks & Mitigations

| Risk | Mitigation |
|------|-----------|
| JWT library supply-chain / CVEs | Pin a mature, narrowly-scoped library (`golang-jwt/jwt/v5` + `keyfunc`); watch go.sum; no hand-rolled verification |
| JWKS endpoint down at startup | Fail fast (documented); gateway mode remains the fallback |
| Owner-id injection via crafted claims | Claim value sanitized (charset/length); claim name configurable so deployments can pick a stable, non-guessable id claim |
| SSE/EventSource cannot send headers | Documented: gateway-fronted SSE or non-browser clients; query-param tokens explicitly rejected (log leakage) |
| Breaking existing clients | Token mode is opt-in (`FLOWSPACE_AUTH_MODE=token`); default behavior byte-identical to today; spec changes additive-only, guarded by `make check-api` |
| Baseline spec has a legacy `BearerAuth` name collision | New scheme named `BearerTokenAuth` — no collision with the v0.1.0 baseline's `BearerAuth` |

## 8. Open Questions (being settled via design gates, 2026-12-03)

**Fallout of the §0 trust-model decision:**

1. **Invalid-token behavior**: when the token layer is active and a presented
   token fails verification (bad signature, expired, malformed), reject with
   `401` or fall back to the X-Owner chain?
2. **Activation & strictness**: is the token layer activated by the presence
   of `FLOWSPACE_AUTH_JWKS_URL` alone (replacing the superseded
   `FLOWSPACE_AUTH_MODE` enum)? Should a strict flag let deployments reject
   tokenless requests entirely (disable the X-Owner fallback)?
3. **Error response shape**: should token-layer `401`s carry
   `WWW-Authenticate: Bearer` (RFC 6750) alongside the JSON envelope? How
   granular are client-facing error reasons?
4. **Token scopes**: does v1 validate any scope/role claim, or is the token
   purely an identity (owner-id) source?

**Token validation & issuer/key configuration:**

5. **Issuer/audience assertions**: keep the draft's optional-config approach
   (`FLOWSPACE_AUTH_ISSUER`/`AUDIENCE` validated only when set), make them
   mandatory, or skip in v1?
6. **Verification key source**: JWKS URL only, or also a static PEM public
   key / shared-secret HMAC for issuers without JWKS?
7. **Clock skew**: allow configurable leeway (e.g. 30s) for `exp`/`nbf`?
   Proposed default: 60s, no env var until needed (YAGNI).

**Carried over from the original draft:**

8. **Service principals**: should a token with a `client_credentials`-style
   marker map to `KindService` instead of `KindUser`? v1 draft: always
   `KindUser`; revisit if the identity service issues service tokens.
9. **SSE token passing**: is gateway-fronted SSE acceptable for the reference
   UI in token mode, or should we add a short-lived signed stream-ticket
   endpoint (POST → one-time ticket → `?ticket=` on the SSE GET)? Deferred —
   the gateway pattern covers it today.
10. **Multiple JWKS sources**: out of scope for v1 (one identity service).

## 9. Success Criteria

1. With `FLOWSPACE_AUTH_MODE=token` + JWKS URL set, a request with a valid
   identity-service-issued JWT resolves to the token's `sub` as owner id —
   visible via `GET /v1/me` — with zero changes to store/session/objectstore
   code.
2. The same request without a token, or with an invalid/expired token, gets
   `401` in the standard error envelope.
3. Default deployments (no new env vars) behave byte-identically to today
   (owner mode; all existing tests pass unchanged).
4. `make -C server check` (fmt + vet + lint + unit + contract + api guard)
   passes with additive-only spec changes.
5. flowspace ships no identity features: no login, no issuance, no user
   store — only verification of externally-issued tokens.
