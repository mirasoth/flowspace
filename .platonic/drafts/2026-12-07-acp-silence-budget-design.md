# ACP Silence Budget — Design Draft

**Date**: 2026-12-07
**Status**: Approved (quick-pass to RFC-001 → IG-001 → code)
**Topic**: Long-silent ACP agent turns must not be killed by a transport deadline shorter than the turn budget.

## Problem

flowspace 0.1.3 hardcodes `acpTextMessageTimeout = 300s` in
`server/internal/acp/transport.go` and uses it as the WebSocket read/write
deadline for every `session/prompt`. The deployment-level turn budget
`FLOWSPACE_ACP_QUERY_TIMEOUT` can be much larger (24h in the xpark-flow chart).
The two liveness domains are therefore inconsistent:

- `flowspace → flowjet` ACP WebSocket: 300s of silence closes the connection.
- `flowspace → client` `/events` SSE: 10s comment heartbeats keep the stream alive.

Observed failure (2026-12-07 06:18–06:24 UTC): a first model call emitted no ACP
text frame for more than five minutes; flowspace closed the WebSocket; flowjet's
background task then failed with `ConnectionError: Transport closed`; flowspace
reported `session/prompt to acp agent: -32603 peer disconnected before response`
and turned the session into an `error` SSE event. The downstream BFF can only
show a generic "real agent unavailable" label.

## Approaches Considered

| Approach | Pros | Cons |
|---|---|---|
| **A. Unified silence budget (chosen)** | Removes the inconsistent hardcoded constant, derives the transport deadline from the existing turn budget, minimal code and no protocol change | A dead peer is only noticed when the (now longer) deadline or turn context expires; no middlebox keepalive |
| B. WebSocket ping/pong keepalive | Also protects against middlebox idle limits, keeps a short deadline | Requires a new goroutine, pong-deadline extension, close coordination; does not fix the config/budget mismatch |
| C. A + B | Most robust | Largest change and test surface; YAGNI for the in-cluster ACP leg |

Recommendation: A. The ACP leg is a ClusterIP WebSocket with no idle-killing
middlebox; the real defect is a hidden second budget, not missing protocol frames.

## Design

1. Add `FLOWSPACE_ACP_IDLE_TIMEOUT` (duration, default = `FLOWSPACE_ACP_QUERY_TIMEOUT`)
   to `server/internal/config`, exposed as `Config.AcpIdleTimeout` and mirrored by
   the Helm chart's `config.acpIdleTimeout`.
2. Define the effective ACP silence budget as
   `max(parsed idle timeout, query timeout)`. A shorter explicit value is clamped,
   so a transport deadline can never truncate a turn the service claims to allow.
3. Thread the effective budget through `session.Config` and every `DialConn` call
   site: chat turns (`Manager.dialTurn`), task executor, and title generator.
   `wsJSONReader` and `wsJSONWriter` carry the per-connection budget instead of a
   package constant.
4. Keep `FLOWSPACE_SSE_HEARTBEAT_INTERVAL` and the SSE heartbeat implementation
   unchanged; the two legs stay independent but both obey their own budgets.
5. Keep the existing query-timeout context as the authoritative end-of-turn
   deadline and the existing SSE error payload contract.

## Invariants

- **INV-1**: effective ACP silence budget ≥ per-turn query budget.
- **INV-2**: read and write deadlines of one ACP connection use the same budget.
- **INV-3**: no ACP connection path uses a hardcoded or defaulting timeout.
- **INV-4**: invalid or too-small configuration cannot shrink the effective budget.
- **INV-5**: the SSE heartbeat contract is unchanged and remains independent.

## Success Criteria

- With `FLOWSPACE_ACP_QUERY_TIMEOUT=24h` and no idle override, a silent agent turn
  is not disconnected at 5 minutes.
- Config unit tests cover default derivation, clamping, and invalid values.
- Transport unit tests prove a longer budget admits a late text frame while a
  shorter budget still produces a deadline error.
- `gofmt`, `go vet`, and the server unit test suite pass.
- README, chart values/template, `rfc-index.md`, `rfc-history.md`, and
  `rfc-namings.md` document the new contract.

## Out of Scope

ACP ping/pong frames, flowjet/soothe agent changes, model/provider tuning, BFF
error-hint changes, and any change to `/events` SSE framing.
