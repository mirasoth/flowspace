# flowspace Terminology Reference

Authoritative terminology reference for flowspace RFC specifications.

---

## Rules

1. All RFCs **MUST** use the terms defined here when referring to project concepts
2. New terms introduced in an RFC **MUST** be registered in this document
3. Deprecated terms **MUST** be removed when the defining RFC is deprecated
4. This document reflects the **current** state of terminology (not historical)

---

## Terms

| Term | Source RFC | Brief Description |
|------|-----------|-------------------|
| Query budget | RFC-001 | `FLOWSPACE_ACP_QUERY_TIMEOUT`; bounds one agent turn through a timeout context. |
| ACP silence budget | RFC-001 | Maximum silence on one ACP WebSocket before its read/write deadline expires. |
| Effective silence budget | RFC-001 | Normalized budget applied to a connection: `max(idle timeout or query budget, query budget)`. |
| SSE heartbeat budget | RFC-001 | `FLOWSPACE_SSE_HEARTBEAT_INTERVAL`; bounds silence on `/events` streams only. |

---

## Usage Guidelines

- **Capitalization**: Use the capitalization shown in the Term column when referring to defined terms
- **First use**: On first use in an RFC, link to this document or the defining RFC
- **Synonyms**: Avoid synonyms; use the canonical term from this table

---

## Related Documents

- [rfc-index.md](rfc-index.md) - RFC index
- [rfc-history.md](rfc-history.md) - Change history
