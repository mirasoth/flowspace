#!/usr/bin/env python3
"""Embed your real ~/.flowjet/config into gitignored chart values for local deploys.

The generated values.local.yaml holds real keys: never commit or package it
(helm -f still reads it from disk). Source config files are never modified.

Usage (from the repository root):
    python3 scripts/gen-local-values.py
    docker build -t flowspace-server:local -f server/Dockerfile server
    helm upgrade --install flowspace ./charts/flowspace -n flowspace \
      --create-namespace -f ./charts/flowspace/values.local.yaml --wait
"""
from __future__ import annotations

import os
import re
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
CHART = ROOT / "charts" / "flowspace"
CONFIG_SRC = Path.home() / ".flowjet" / "config"
OUT = CHART / "values.local.yaml"

# ${VAR} in the nano.yml header comment is explanatory, not a real placeholder.
IGNORED_VARS = {"VAR"}
# The chart injects this DSN from a Secret; it is not a value to collect locally.
CHART_SUPPLIED_VARS = {"SOOTHE_POSTGRES_BASE_DSN"}

# Replacements for desktop sqlite/sqlite_vec state config. The DSN reference is
# resolved in the pod, so no credentials are written into the generated values.
PG_STATE_BLOCKS = {
    "persistence": """persistence:
  default_backend: postgresql
  postgres_base_dsn: "${SOOTHE_POSTGRES_BASE_DSN}"
  postgres_databases:
    checkpoints: soothe_checkpoints
    metadata: soothe_metadata
    vectors: soothe_vectors
    memory: soothe_memory
""",
    "vector_stores": """vector_stores:
  - name: pgvector
    provider_type: pgvector
    dsn: null  # auto-resolved to the vectors database from postgres_base_dsn
    index_type: hnsw
""",
    "vector_store_router": """vector_store_router:
  default: "pgvector:soothe_default"
""",
}

# Linux posture: sandbox on, landlock file isolation, no network policy.
# Only the embedded copy is rewritten, never the desktop source config.
SANDBOX_ENV = "FLOWSPACE_FLOWJET_SANDBOX"
_TRUE = {"1", "true", "yes", "on"}
_FALSE = {"0", "false", "no", "off"}


def _env_tristate(name: str, default: bool) -> bool:
    raw = os.environ.get(name, "").strip().lower()
    if raw in _TRUE:
        return True
    if raw in _FALSE:
        return False
    return default


def _sandbox_enabled() -> bool:
    """Sandbox isolation is ON by default; `=0` disables it entirely."""
    return _env_tristate(SANDBOX_ENV, True)


def _network_restricted() -> bool:
    """Network restriction is OFF by default; `=1` selects bwrap isolation."""
    return _env_tristate("FLOWSPACE_FLOWJET_NETWORK", False)


class LiteralStr(str):
    """Marker so PyYAML dumps the value as a literal block (|)."""


def _literal_representer(dumper: yaml.SafeDumper, data: LiteralStr):
    return dumper.represent_scalar("tag:yaml.org,2002:str", data, style="|")


yaml.add_representer(LiteralStr, _literal_representer, Dumper=yaml.SafeDumper)


def _adapt_for_container(
    nano: str, sandbox_enabled: bool = True, network_restricted: bool = False
) -> str:
    """Rewrite security.sandbox for Linux (sandbox on, landlock, no policy)."""
    canonical = _replace_os_sandbox_block(sandbox_enabled, network_restricted)
    lines = nano.splitlines(keepends=True)
    out: list[str] = []
    i = 0
    replaced = False
    in_security = False
    security_seen = False
    while i < len(lines):
        line = lines[i]
        stripped = line.rstrip("\r\n")
        if re.match(r"^security:\s*(?:#.*)?$", stripped):
            in_security = True
            security_seen = True
            out.append(line)
            i += 1
            continue
        if re.match(r"^(?:  )?sandbox:\s*(?:#.*)?$", stripped) and (
            in_security or stripped.startswith("sandbox:")
        ):
            # Drop the old sandbox comment block; it describes removed policy.
            while out and out[-1].lstrip().startswith("#"):
                out.pop()
            out.append(canonical)
            replaced = True
            i += 1
            # Consume the block's indented children and its trailing blanks.
            while i < len(lines) and (
                lines[i].strip() == "" or lines[i][:1] in (" ", "\t")
            ):
                i += 1
            continue
        if stripped and not stripped.startswith((" ", "\t", "#")):
            in_security = False
        out.append(line)
        i += 1
    if not replaced:
        if security_seen:
            for idx, line in enumerate(out):
                if re.match(r"^security:\s*(?:#.*)?$", line.rstrip("\r\n")):
                    j = idx + 1
                    while j < len(out):
                        nxt = out[j].rstrip("\r\n")
                        if nxt and not nxt.startswith((" ", "\t", "#")):
                            break
                        j += 1
                    out.insert(j, canonical)
                    break
        else:
            out.append("\nsecurity:\n")
            out.append(canonical)
        print("note: no security.sandbox block in source; inserted explicit sandbox default")
    return "".join(out)


def _replace_os_sandbox_block(sandbox_enabled: bool, network_restricted: bool) -> str:
    """Rebuild flowjet 2.4.0's ``security.sandbox``: file isolation on, no policy."""
    enabled = "true" if sandbox_enabled else "false"
    tier = "auto" if network_restricted else "landlock"
    posture = (
        "  # bwrap network isolation (egress denied)\n"
        if network_restricted
        else "  # landlock file isolation, network unrestricted\n"
    )
    return (
        "  # flowspace defaults: sandbox on, no network policy object.\n"
        f"{posture}"
        "  # Override with FLOWSPACE_FLOWJET_{NETWORK,SANDBOX} on regeneration.\n"
        "  sandbox:\n"
        f"    enabled: {enabled}\n"
        "    backend:\n"
        "      type: os_sandbox\n"
        "      os_sandbox:\n"
        f"        linux_tier: {tier}\n"
        "        allow_degraded: true\n"
        "\n"
    )


def _use_postgres(nano: str) -> str:
    """Replace desktop sqlite/sqlite_vec state config with PostgreSQL/pgvector.

    The chart injects SOOTHE_POSTGRES_BASE_DSN into the flowjet pod, so the
    embedded copy only carries the reference. All other keys stay verbatim.
    """
    lines = nano.splitlines(keepends=True)
    out: list[str] = []
    seen: set[str] = set()
    i = 0
    while i < len(lines):
        stripped = lines[i].strip()
        if stripped.endswith(":") and stripped[:-1] in PG_STATE_BLOCKS and not lines[i][:1].isspace():
            key = stripped[:-1]  # strip the trailing ':'
            while out and out[-1].lstrip().startswith("#"):
                out.pop()
            i += 1
            while i < len(lines) and (not lines[i].strip() or lines[i][:1].isspace()):
                i += 1
            out.append(PG_STATE_BLOCKS[key])
            seen.add(key)
            continue
        out.append(lines[i])
        i += 1
    for key, block in PG_STATE_BLOCKS.items():
        if key not in seen:
            out.append("\n" + block)
    return "".join(out)


def main() -> None:
    contents: dict[str, str] = {}
    for name in ("nano.yml", "soothe.yml"):
        src = CONFIG_SRC / name
        if not src.is_file():
            raise SystemExit(f"missing {src}")
        contents[name] = src.read_text()
    sandbox = _sandbox_enabled()
    network = _network_restricted()
    contents["nano.yml"] = _use_postgres(
        _adapt_for_container(contents["nano.yml"], sandbox, network)
    )

    placeholders: set[str] = set()
    for text in contents.values():
        placeholders |= set(re.findall(r"\$\{(\w+)\}", text))
    placeholders -= IGNORED_VARS | CHART_SUPPLIED_VARS

    env = {v: os.environ[v] for v in sorted(placeholders) if v in os.environ}
    missing = sorted(placeholders - set(env))

    values = {
        "image": {
            "repository": "flowspace-server",
            "tag": "local",
            "pullPolicy": "IfNotPresent",
        },
        # NodePort for LAN access: API 30820 → 8620, web 30821 → 80.
        "service": {
            "type": "NodePort",
            "nodePort": 30820,
        },
        # Exact browser origins (wildcards are rejected); covers LAN + localhost.
        "config": {
            "corsAllowedOrigins": ",".join([
                "http://100.87.164.89:8080",
                "http://100.87.164.89:8620",
                "http://100.87.164.89:30821",
                "http://100.87.164.89:30820",
                "http://localhost:8080",
                "http://127.0.0.1:8080",
                "http://localhost:8620",
                "http://127.0.0.1:8620",
            ]),
        },
        "postgresql": {
            "image": {
                "repository": "registry.cn-hangzhou.aliyuncs.com/lacogito/pgvector",
                "tag": "pg17",
            }
        },
        "minio": {
            "image": {
                "repository": "registry.cn-hangzhou.aliyuncs.com/lacogito/minio",
                "tag": "RELEASE.2025-05-24T17-08-30Z",
            },
            "createBucket": {
                "image": {
                    "repository": "registry.cn-hangzhou.aliyuncs.com/lacogito/minio-mc",
                    "tag": "latest",
                }
            },
        },
        "flowjet": {
            "config": {
                "fromFiles": True,
                # Verbatim contents as literal blocks (never copied into the chart).
                "nanoContent": LiteralStr(contents["nano.yml"]),
                "sootheContent": LiteralStr(contents["soothe.yml"]),
                "env": env,
            }
        },
        "web": {
            "enabled": True,
            "image": {
                "repository": "flowspace-web",
                "tag": "local",
                "pullPolicy": "IfNotPresent",
            },
            "service": {
                "type": "NodePort",
                "nodePort": 30821,
            },
            # UI and API are on different ports: browser needs the full API URL.
            "config": {
                "apiBase": "http://100.87.164.89:8620/v1",
            },
        },
    }

    with OUT.open("w") as f:
        f.write("# Local deploy values — generated; DO NOT COMMIT OR PACKAGE\n")
        yaml.safe_dump(values, f, sort_keys=False, default_flow_style=False,
                       allow_unicode=True)

    print(f"wrote {OUT.relative_to(ROOT)} with {len(env)} env vars")
    print(
        "sandbox posture: "
        + ("ON" if sandbox else "OFF")
        + " | network restriction: "
        + ("ON (bwrap)" if network else "OFF (default)")
    )
    print("agent state: PostgreSQL/pgvector (DSN injected by the chart)")
    if missing:
        print("unset placeholders (left empty, harmless if unused):",
              ", ".join(missing))
    print("embedded config:", ", ".join(sorted(contents)))


if __name__ == "__main__":
    main()
