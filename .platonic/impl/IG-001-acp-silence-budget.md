# ACP Silence Budget Implementation Architecture

> Implementation guide for a turn-derived ACP WebSocket silence budget in flowspace.
>
> **Crate/Module**: `github.com/mirasoth/flowspace` (Go server)
> **Source**: Derived from `RFC-001-acp-silence-budget`
> **Related RFCs**: ---
> **Language**: Go
> **Framework**: gorilla/websocket + coder/acp-go-sdk

---

## 1. Overview

Replace the package-level `acpTextMessageTimeout` constant with a per-connection
duration supplied by the normalized server configuration. The effective value is
`max(FLOWSPACE_ACP_IDLE_TIMEOUT or query budget, query budget)`, and the same
value feeds both the WebSocket reader and writer deadlines on every ACP
connection path.

### 1.1 Purpose

This document specifies the implementation architecture for RFC-001 and maps
each invariant to concrete Go types, call sites, configuration, and tests.

### 1.2 Scope

**In Scope**:
- `FLOWSPACE_ACP_IDLE_TIMEOUT` config variable and `config.Load` normalization.
- Propagation through `main.go`, `session.Manager`, task `Executor`, `TitleGenerator`, and `acp.DialConn`.
- Deadline handling in `wsJSONReader` / `wsJSONWriter`.
- Chart value/env wiring, README config table, unit and WebSocket tests.

**Out of Scope**:
- ACP ping/pong frames, SSE heartbeat changes, agent-side changes, BFF/UI changes.

### 1.3 Spec Compliance

This guide MUST NOT contradict RFC-001; INV-1..INV-5 are preserved and mapped in
Appendix A. No speculative behaviour is added.

---

## 2. Architectural Position

### 2.1 System Context

```
client ──/events SSE (10s comment heartbeats)──► flowspace
                                                   │
                            ACP WebSocket ◄────────┘ (this guide's deadline budget)
                                                   │
                                                   ▼
                                                flowjet
```

### 2.2 Dependency Graph

```
config.Load ──► cmd/flowspace-server/main.go ──► session.Config
                                                   ├─► Manager.dialTurn
                                                   ├─► Executor.runTask
                                                   └─► NewTitleGenerator
                                                          │
                                                          ▼
                                                  acp.DialConn(idleTimeout)
                                                          ├─► wsJSONReader
                                                          └─► wsJSONWriter
```

### 2.3 Module Responsibilities

| Module | Responsibility | Dependencies |
|--------|----------------|--------------|
| `internal/config` | Declare env var, parse/normalize effective budget | `env.go` table |
| `internal/acp` | Apply one deadline budget to reader/writer; validate positive input | gorilla/websocket, acp-go-sdk |
| `internal/session` | Carry and forward the budget on every dial path | `internal/acp` |
| `cmd/flowspace-server` | Wire config into session manager and titler | `internal/config`, `internal/session` |
| `charts/flowspace` | Expose `config.acpIdleTimeout` and set env | Helm values |

### 2.4 Dependency Constraints

- `internal/acp` **MUST NOT** import `internal/config`; it receives the duration as a parameter (avoids an import cycle and keeps the transport independently testable).
- `internal/session` **MUST** pass its configured budget to `DialConn`; no silent default.
- `internal/config` **MUST** be the only package that reads `os.Getenv` for this value.

---

## 3. Module Structure

```
server/
├── cmd/flowspace-server/main.go        # config → session.Config / titler wiring
├── internal/
│   ├── config/
│   │   ├── env.go                     # EnvAcpIdleTimeout + Vars row
│   │   ├── config.go                  # AcpIdleTimeout + normalization
│   │   └── config_test.go             # NEW: budget normalization tests
│   ├── acp/
│   │   ├── transport.go               # per-connection idleTimeout on reader/writer
│   │   ├── client.go                  # DialConn(idleTimeout) + validation
│   │   ├── transport_test.go          # NEW: real WebSocket deadline tests
│   │   └── client_test.go             # NEW: DialConn rejects non-positive budget
│   └── session/
│       ├── manager.go                 # Config.ACPIldeTimeout, dialTurn
│       ├── executor.go                # executor call site
│       ├── titler.go                  # constructor param + call site
│       └── config_wiring_test.go      # NEW: manager config propagation
charts/flowspace/
├── values.yaml                        # config.acpIdleTimeout
└── templates/deployment.yaml          # FLOWSPACE_ACP_IDLE_TIMEOUT
README.md                              # config table
```

---

## 4. Core Types

### 4.1 `config.Config` (additive field)

```go
// AcpIdleTimeout bounds silence on one ACP WebSocket. Load() normalizes it so
// it is never shorter than AcpQueryTimeout (RFC-001 INV-1).
AcpIdleTimeout time.Duration
```

| Field | Type | Description |
|-------|------|-------------|
| `AcpQueryTimeout` | `time.Duration` | Existing per-turn budget. |
| `AcpIdleTimeout` | `time.Duration` | Effective ACP silence budget after normalization. |

### 4.2 `session.Config` (additive field)

```go
// ACPIldeTimeout is the effective ACP WebSocket silence budget for every dial
// path in this manager (RFC-001 INV-3).
ACPIldeTimeout time.Duration
```

`DefaultConfig()` sets `ACPIldeTimeout: defaultQueryTimeout` so in-package tests
and direct users get a valid budget.

### 4.3 Transport adapters

```go
type wsJSONWriter struct {
    conn        *websocket.Conn
    wmu         sync.Mutex
    idleTimeout time.Duration
}

type wsJSONReader struct {
    conn        *websocket.Conn
    mu          sync.Mutex
    buf         []byte
    eof         bool
    readErr     error
    idleTimeout time.Duration
}
```

Both are constructed by `acp.DialConn` with the same value (INV-2). The package
constant `acpTextMessageTimeout` is removed.

---

## 5. Key Interfaces

### 5.1 `acp.DialConn`

```go
func DialConn(
    ctx context.Context,
    url, storedSessionID, cwd string,
    onUpdate SessionUpdateFunc,
    idleTimeout time.Duration,
) (*Conn, error)
```

| Contract | Description |
|----------|-------------|
| Positive budget | `idleTimeout <= 0` returns an error before dialing (INV-3). |
| Same budget | One value is used for `wsJSONWriter`, `wsJSONReader`, `WriteClose`. |
| Handshake unchanged | initialize / session-new / session-load timeouts are not affected. |

### 5.2 `session.NewTitleGenerator`

```go
func NewTitleGenerator(
    st TitleStore, agentURL string, broadcaster *Broadcaster,
    acpIdleTimeout time.Duration,
) *TitleGenerator
```

`titleDialer` remains unchanged; tests that inject a fake dialer are unaffected.

### 5.3 `session.Manager.dialTurn`

```go
return hostacp.DialConn(ctx, m.config.AgentURL, storedAcpSession,
    workspaceCwd(workspaceID), m.streamHandler(sessionID, outcome),
    m.config.ACPIldeTimeout)
```

---

## 6. Implementation Details

### 6.1 Budget normalization (`config.Load`)

1. `queryTimeout := Duration(EnvAcpQueryTimeout, 30*time.Minute)`.
2. `idleTimeout := Duration(EnvAcpIdleTimeout, queryTimeout)`.
3. `if idleTimeout < queryTimeout { idleTimeout = queryTimeout }` (INV-1/INV-4).
4. Store both values in `Config`; `Duration` already rejects non-positive and unparsable strings.

### 6.2 Deadline application

- `wsJSONWriter.Write`: `SetWriteDeadline(time.Now().Add(w.idleTimeout))`.
- `wsJSONWriter.WriteClose`: same budget for the close frame.
- `wsJSONReader.Read`: `SetReadDeadline(time.Now().Add(r.idleTimeout))` before each `ReadMessage`.
- Control frames, text-frame buffering, EOF classification, and SDK scanner use remain byte-for-byte unchanged.

### 6.3 Error semantics

`DialConn` validates the budget before `Dial` and returns
`fmt.Errorf("acp idle timeout must be positive: %s", idleTimeout)` on invalid
input. Existing `wrapOp` annotations and `finishFailedTurn` error events are
reused; no new error type or SSE payload field.

---

## 7. Error Handling

| Error Category | Handling Approach |
|----------------|-------------------|
| Invalid/non-positive idle timeout | `config.Duration` falls back to query budget; `DialConn` fails loudly if a caller bypasses config. |
| ACP read deadline exceeded | Unchanged `wsJSONReader.readErr` → SDK `peer disconnected` → structured `event: error`. With the invariant, it cannot precede the turn context deadline. |
| Turn context deadline exceeded | Unchanged `session.Manager` branch → `ErrQueryTimeout` and existing user-facing message. |
| Write/close deadline exceeded | Unchanged transport error from `WriteMessage`. |

---

## 8. Configuration

### 8.1 Configuration Options

```go
const EnvAcpIdleTimeout = "FLOWSPACE_ACP_IDLE_TIMEOUT"
```

`Vars` row: `{EnvAcpIdleTimeout, KindDuration, "30m", false, "ACP WebSocket silence budget; never shorter than the per-turn agent timeout"}`.

### 8.2 Defaults

| Option | Default | Description |
|--------|---------|-------------|
| `FLOWSPACE_ACP_QUERY_TIMEOUT` | `30m` | Existing per-turn budget; unchanged. |
| `FLOWSPACE_ACP_IDLE_TIMEOUT` | `30m` (equals query budget default) | Effective value derives from query budget when unset; smaller values clamped. |
| `config.acpIdleTimeout` (chart) | `30m` | Rendered into `FLOWSPACE_ACP_IDLE_TIMEOUT`. |
| `FLOWSPACE_SSE_HEARTBEAT_INTERVAL` | `10s` | Unchanged (INV-5). |

---

## 9. Testing Strategy

### 9.1 Unit Tests

| Component | Test Focus |
|-----------|------------|
| `config.Load` | default derivation, 24h query → 24h idle, clamp `5m` → `30m`, honour `2h`, invalid value fallback |
| `acp.DialConn` | non-positive budget rejected before network dial |
| `session.Config` | `DefaultConfig` budget > 0 and `NewManager` retains it |
| `acp` adapters | writer and reader receive the same budget from one constructor path |

### 9.2 Integration Tests

`server/internal/acp/transport_test.go` uses `httptest.NewServer` +
`websocket.Upgrader` to exercise real WebSocket reads:

- server sends a text frame after ~300ms; reader with `1s` budget returns the frame;
- same delayed frame; reader with `100ms` budget returns a deadline error;
- a text frame breaks the SDK scanner line correctly (`"hello\n"`).

These are cross-component (HTTP server ↔ WebSocket ↔ adapter) tests without
requiring a real flowjet agent.

### 9.3 Test Utilities

```go
func newWSJSONPair(t *testing.T, idle time.Duration) (*websocket.Conn, *wsJSONWriter, *wsJSONReader) {
    // httptest server upgrades, client dials, adapters share the same conn.
}
```

No feature flags are needed; tests live next to the packages they cover.

---

## 10. Coding Plan

**Total Tasks**: 12
**Estimated Files**: 5 new / 10 modified

The plan is ordered by dependency: configuration → transport → call-site wiring
→ docs → verification, with tests paired to each functional change.

### 10.1 Task Breakdown

#### Task 1: Declare config variable
**Action**: Modify
**File(s)**: `server/internal/config/env.go`
**Guide Section**: Section 8.1
**Description**: Add `EnvAcpIdleTimeout` and its `Vars` row.
**Deliverables**: Single authoritative env name and documentation row.
**Dependencies**: none

#### Task 2: Normalize config value
**Action**: Modify
**File(s)**: `server/internal/config/config.go`
**Guide Section**: Sections 4.1, 6.1
**Description**: Add `AcpIdleTimeout`, compute query budget once, derive/clamp idle budget.
**Deliverables**: `AcpIdleTimeout` field, invariant in `Load`.
**Dependencies**: Task 1

#### Task 3: Unit tests for config normalization
**Action**: Create
**File(s)**: `server/internal/config/config_test.go`
**Guide Section**: Section 9.1
**Description**: Table-driven `t.Setenv` tests for all defaults/clamps/invalid values.
**Test Cases**: default; 24h query; clamp; extend; invalid.
**Dependencies**: Task 2

#### Task 4: Per-connection transport deadline
**Action**: Modify
**File(s)**: `server/internal/acp/transport.go`
**Guide Section**: Sections 4.3, 6.2
**Description**: Remove the constant, add `idleTimeout` to both adapters and use it in read/write/close deadlines.
**Deliverables**: No package-level ACP deadline constant remains.
**Dependencies**: none

#### Task 5: Thread budget through `DialConn`
**Action**: Modify
**File(s)**: `server/internal/acp/client.go`
**Guide Section**: Section 5.1
**Description**: Add `idleTimeout` parameter, validate positivity before dialing, construct both adapters with it.
**Deliverables**: Single explicit budget per connection; existing handshake unchanged.
**Dependencies**: Task 4

#### Task 6: Transport + DialConn tests
**Action**: Create
**File(s)**: `server/internal/acp/transport_test.go`, `server/internal/acp/client_test.go`
**Guide Section**: Section 9.2
**Description**: Real WebSocket deadline tests and non-positive budget rejection.
**Test Cases**: late frame with long budget; late frame with short budget; shared budget; invalid budget.
**Dependencies**: Tasks 4, 5

#### Task 7: Session config and chat turn wiring
**Action**: Modify
**File(s)**: `server/internal/session/manager.go`
**Guide Section**: Sections 4.2, 5.3
**Description**: Add `ACPIldeTimeout` to `Config`/`DefaultConfig` and pass it in `dialTurn`.
**Deliverables**: Manager obeys effective budget.
**Dependencies**: Task 5

#### Task 8: Executor and titler wiring
**Action**: Modify
**File(s)**: `server/internal/session/executor.go`, `server/internal/session/titler.go`
**Guide Section**: Section 5.2
**Description**: Forward `e.mgr.config.ACPIldeTimeout`; add constructor parameter and forward in titler dialer closure.
**Deliverables**: All three dial paths wired.
**Dependencies**: Tasks 5, 7

#### Task 9: Startup wiring
**Action**: Modify
**File(s)**: `server/cmd/flowspace-server/main.go`
**Guide Section**: Section 2.3
**Description**: Pass `cfg.AcpIdleTimeout` into `session.Config` and `NewTitleGenerator`.
**Deliverables**: Binary applies the configured budget.
**Dependencies**: Tasks 2, 7, 8

#### Task 10: Session wiring unit test
**Action**: Create
**File(s)**: `server/internal/session/config_wiring_test.go`
**Guide Section**: Section 9.1
**Description**: Assert `DefaultConfig` budget positivity and `NewManager` retains the supplied value.
**Test Cases**: default config; explicit budget retained.
**Dependencies**: Task 7

#### Task 11: Chart and README documentation
**Action**: Modify
**File(s)**: `charts/flowspace/values.yaml`, `charts/flowspace/templates/deployment.yaml`, `README.md`
**Guide Section**: Section 8
**Description**: Add `config.acpIdleTimeout: "30m"`, render `FLOWSPACE_ACP_IDLE_TIMEOUT`, document the variable and invariant.
**Deliverables**: Deployable config surface and user-facing docs.
**Dependencies**: Task 1

#### Task 12: Verification
**Action**: Verify
**File(s)**: whole server + chart
**Guide Section**: Section 10.3
**Description**: `gofmt`, `go vet ./...`, `go test ./...`, `helm template` (if available), grep for the removed constant.
**Dependencies**: Tasks 1–11

### 10.2 Execution Order

1. Tasks 1–3 (config + tests)
2. Tasks 4–6 (transport + tests)
3. Tasks 7–10 (wiring + tests)
4. Task 11 (docs/chart)
5. Task 12 (verification)

### 10.3 Verification Checklist

- [x] All tasks completed
- [x] Project builds without errors (`go build ./...`, `go vet ./...`)
- [x] Unit tests pass (`go test ./...`)
- [x] Integration-style WebSocket tests pass (`internal/acp/transport_test.go`)
- [x] All RFC-001 invariants covered (Appendix A)
- [x] No `acpTextMessageTimeout` references remain in Go code (historical mentions in design docs are intentional)

---

## 11. Migration / Compatibility

### 11.1 Breaking Changes

`acp.DialConn` gains a required `idleTimeout` parameter; all in-repo call sites
are updated in this guide. External Go consumers of `internal/acp` are not
supported (Go `internal` package boundary).

### 11.2 Migration Path

Existing deployments need no change: with `FLOWSPACE_ACP_QUERY_TIMEOUT=24h` and
no idle override, the effective ACP deadline becomes 24h automatically. Setting
`FLOWSPACE_ACP_IDLE_TIMEOUT` explicitly is optional.

---

## Appendix A: RFC Requirement Mapping

| RFC Requirement | Guide Section | Implementation |
|-----------------|---------------|----------------|
| INV-1 effective ≥ query budget | 6.1 | `config.Load` clamp |
| INV-2 reader/writer same budget | 4.3, 5.1, 6.2 | `DialConn` constructs both with one duration |
| INV-3 every dial path explicit | 5.1–5.3, Tasks 7–9 | manager, executor, titler, main |
| INV-4 invalid/too-small values | 6.1, 7 | `Duration` fallback + clamp + `DialConn` validation |
| INV-5 SSE heartbeat unchanged | 2.1, 8.2 | no changes to SSE heartbeat code |
| Query timeout remains authoritative | 6.3, 7 | unchanged `session.Manager` timeout branch |

---

## Appendix B: Revision History

| Date | RFC Version | Changes |
|------|-------------|---------|
| 2026-12-07 | RFC-001 Draft | Initial guide |
