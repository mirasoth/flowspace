# RFC-001-acp-silence-budget: ACP Silence Budget

**Status**: Draft
**Authors**: XparkFlow / flowspace maintainers
**Created**: 2026-12-07
**Last Updated**: 2026-12-07
**Depends on**: ---
**Supersedes**: ---
**Stage**: Core
**Kind**: Architecture Design

---

## 1. Abstract

This RFC defines the liveness contract between a flowspace agent turn and its
ACP WebSocket connection to the agent (flowjet). The transport's silence budget
must be derived from the same per-turn budget that bounds the turn, so a silent
but legitimate agent turn is never disconnected by a shorter hidden deadline. It
replaces the hardcoded 300-second ACP text-message deadline with one explicit,
configurable, and consistently wired budget.

---

## 2. Scope and Non-Goals

### 2.1 Scope

This RFC defines:

* The ACP silence budget and its relationship to the per-turn query budget.
* The configuration surface and the effective-value invariant.
* The required wiring of that budget through every ACP connection path.
* Error/deadline semantics for silent turns.
* The boundary between the ACP WebSocket leg and the `/events` SSE leg.

### 2.2 Non-Goals

This RFC does **not** define:

* ACP protocol changes such as ping/pong keepalive frames.
* Changes to the SSE comment heartbeat interval or framing.
* Agent-side (flowjet/soothe) behaviour, model selection, or provider tuning.
* Any downstream BFF/UI error presentation.
* A new turn-execution state machine; the existing query-timeout context remains authoritative.

---

## 3. Background & Motivation

flowspace 0.1.3 used a package constant (300 seconds) as the WebSocket
read/write deadline for ACP text messages, while `FLOWSPACE_ACP_QUERY_TIMEOUT`
bounds the whole turn and defaults to 30 minutes (24 hours in the xpark-flow
deployment). The SSE heartbeat keeps `flowspace → client` streams alive every
10 seconds, but nothing keeps the `flowspace → flowjet` ACP leg alive. A first
model call that emits no ACP text frame for more than five minutes therefore
closes the ACP connection; the agent's eventual response fails on a closed
transport and the turn is surfaced as `peer disconnected before response`.

The defect is a hidden second budget, not an absence of protocol frames. A
service that advertises an N-hour turn budget must not enforce a 5-minute
transport budget on the same turn.

---

## 4. Design Principles

1. **One budget authority**: the per-turn query budget is the reference point for the ACP silence budget.
2. **Silence is not failure**: a silent in-flight turn is legitimate until the turn budget expires.
3. **Fail-safe configuration**: misconfiguration can extend, but never shorten, the effective transport budget relative to the turn budget.
4. **Complete wiring**: every ACP connection path obeys the same effective budget; no hidden constants.
5. **Leg independence**: the `/events` SSE heartbeat and the ACP WebSocket deadline are separate mechanisms with separate, documented budgets.

---

## 5. Specification

### 5.1 Concepts

The canonical terms below follow [rfc-namings.md](rfc-namings.md).

| Concept | Definition |
|---|---|
| Query budget | `FLOWSPACE_ACP_QUERY_TIMEOUT`; bounds one agent turn through a `context.WithTimeout`. |
| ACP silence budget | Maximum allowed silence on one ACP WebSocket before its read/write deadline expires. |
| Effective silence budget | The budget actually applied to an ACP connection after configuration normalization. |
| SSE heartbeat budget | `FLOWSPACE_SSE_HEARTBEAT_INTERVAL`; bounds silence on `/events` streams only. |

### 5.2 Configuration Contract

* `FLOWSPACE_ACP_QUERY_TIMEOUT` retains its meaning, default (`30m`), and duration parsing rules.
* `FLOWSPACE_ACP_IDLE_TIMEOUT` is a new duration variable. Its default is the effective query budget.
* `FLOWSPACE_SSE_HEARTBEAT_INTERVAL` is unchanged.
* The chart exposes the new variable as `config.acpIdleTimeout` with the same default semantics.
* Duration parsing follows the existing config rules: humantime strings or bare seconds; invalid/non-positive values fall back to the default.

### 5.3 Effective-Value Invariant

The effective ACP silence budget MUST be:

```
effective = max(FLOWSPACE_ACP_IDLE_TIMEOUT or query budget, query budget)
```

**INV-1**: `effective >= query budget` at all times.
**INV-4**: an explicit idle timeout smaller than the query budget is clamped upward; an invalid value falls back to the query budget.

### 5.4 Architecture and Data Flow

```
FLOWSPACE_ACP_QUERY_TIMEOUT ─┐
FLOWSPACE_ACP_IDLE_TIMEOUT ──┴─► config.Load (normalize) ─► session.Config
                                   ├─► Manager.dialTurn ─────┐
                                   ├─► task Executor ────────┼─► acp.DialConn(effective)
                                   └─► TitleGenerator ───────┘        ├─► wsJSONReader (read deadline)
                                                                      └─► wsJSONWriter (write/close deadline)
```

**INV-2**: `wsJSONReader` and `wsJSONWriter` of one connection MUST use the same effective budget.
**INV-3**: chat turns, task-executor turns, and title generation MUST each receive the effective budget; no path MAY use a package-level constant or an implicit default.
**INV-5**: the SSE heartbeat path MUST NOT be modified by this contract and MUST remain below the client's read-idle timeout.

### 5.5 Deadline and Error Semantics

* A read deadline is refreshed before each ACP `ReadMessage`; a write deadline before each `WriteMessage` / close-frame write, as before — only the duration changes.
* The query-timeout context remains the authoritative end-of-turn deadline. When it expires, the existing timeout classification and structured error event apply.
* When the effective budget equals the query budget, the transport deadline cannot fire earlier than the turn context; the existing `session.Manager` timeout branch stays the primary failure path.
* The `event: error` SSE payload shape is unchanged.

---

## 6. Examples

| Query budget | Idle override | Effective silence budget | Behaviour |
|---|---|---|---|
| `30m` | unset | `30m` | Silent turn survives to the 30m context deadline. |
| `24h` | unset | `24h` | The five-minute disconnect no longer occurs. |
| `30m` | `5m` | `30m` | Too-small value clamped upward. |
| `30m` | `2h` | `2h` | Larger value honoured; context still cancels at 30m. |
| `30m` | `garbage` | `30m` | Invalid value falls back. |

---

## 7. Relationship to Other RFCs

None; this is the first formal RFC in this project.

---

## 8. Open Questions

* none. ACP ping/pong keepalive is explicitly deferred as out of scope; it would be a separate RFC if middlebox idle limits are ever observed.

---

## 9. Conclusion

The ACP transport and the turn executor now share one budget authority. Long,
silent agent turns fail only through the documented turn timeout, never through
a hidden shorter transport deadline.

> The transport's silence budget is a consequence of the turn budget, not an independent hidden clock.
