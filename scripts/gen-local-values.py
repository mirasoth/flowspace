#!/usr/bin/env python3
"""Generate charts/flowspace/values.local.yaml for a local k8s deploy.

Reads ~/.flowjet/config/{nano.yml,soothe.yml} and writes a gitignored (and
.helmignored) values.local.yaml that:

  * enables flowjet.config.fromFiles and embeds both configs as multi-line
    values (no config files in the chart, no secrets in a packaged .tgz);
    `security.sandbox` is adapted for Linux (landlock, no network policy),
  * fills ${VAR} placeholders from the shell (keys stay env-only),
  * pins the locally-built server/web images and cached dependency images,
  * sets the API and web Services to NodePort (30820 / 30821) so they are
    reachable from the Tailscale LAN without port-forwarding.

The generated values.local.yaml contains real API keys — it is gitignored AND
excluded by charts/flowspace/.helmignore. Never commit or package it.
`helm -f` reads it directly from disk (bypassing .helmignore), so local installs
work.

Usage (from the repository root; the Docker build context is server/):
    python3 scripts/gen-local-values.py
    docker build -t flowspace-server:local -f server/Dockerfile server
    docker build -t flowspace-web:local -f web/Dockerfile .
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

# Container posture: enabled=true, landlock (file-only), no network policy.
# The desktop value is not inherited (Seatbelt policy/bwrap tier would change
# egress); only the embedded copy is rewritten.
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
    """Rewrite `security.sandbox` for Linux: enabled, landlock, no policy.

    The desktop value is not inherited (Seatbelt policy / bwrap tier would
    change egress). FLOWSPACE_FLOWJET_NETWORK=1 selects bwrap;
    FLOWSPACE_FLOWJET_SANDBOX=0 disables the sandbox. The source file is
    never modified — only the embedded copy.
    """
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
    """Rebuild ``security.sandbox``: file isolation on, no network policy."""
    enabled = "true" if sandbox_enabled else "false"
    tier = "auto" if network_restricted else "landlock"
    return (
        "  # flowspace defaults: sandbox ON (file isolation), network policy OFF\n"
        "  # (NO network restriction). landlock confines files without\n"
        "  # --unshare-net, so tools keep normal egress. Regenerate with\n"
        "  # FLOWSPACE_FLOWJET_NETWORK=1 to isolate the network too, or\n"
        "  # FLOWSPACE_FLOWJET_SANDBOX=0 to disable the sandbox entirely.\n"
        "  sandbox:\n"
        f"    enabled: {enabled}\n"
        "    backend:\n"
        "      type: os_sandbox\n"
        "      os_sandbox:\n"
        f"        linux_tier: {tier}\n"
        "        allow_degraded: true\n"
        "\n"
    )


def main() -> None:
    contents: dict[str, str] = {}
    for name in ("nano.yml", "soothe.yml"):
        src = CONFIG_SRC / name
        if not src.is_file():
            raise SystemExit(f"missing {src}")
        contents[name] = src.read_text()
    sandbox = _sandbox_enabled()
    network = _network_restricted()
    contents["nano.yml"] = _adapt_for_container(contents["nano.yml"], sandbox, network)

    placeholders: set[str] = set()
    for text in contents.values():
        placeholders |= set(re.findall(r"\$\{(\w+)\}", text))
    placeholders -= IGNORED_VARS

    env = {v: os.environ[v] for v in sorted(placeholders) if v in os.environ}
    missing = sorted(placeholders - set(env))

    values = {
        "image": {
            "repository": "flowspace-server",
            "tag": "local",
            "pullPolicy": "IfNotPresent",
        },
        # NodePort so the API is reachable from the Tailscale LAN without
        # port-forwarding. 30820 = API (→8620), 30821 = web (→80).
        "service": {
            "type": "NodePort",
            "nodePort": 30820,
        },
        # Allow browser origins from the Tailscale LAN. The server rejects
        # wildcard CORS; list exact origins. Covers both NodePort and
        # port-forward access patterns.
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
                # Verbatim config contents embedded as literal blocks. The
                # source files are never copied into the chart, so they cannot
                # leak into a packaged .tgz (see .helmignore).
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
            # Point the UI at the API server's Tailscale-reachable URL.
            # The UI and API are on different ports (8080 vs 8620 via
            # port-forward), so the browser needs an explicit API base.
            "config": {
                "apiBase": "http://100.87.164.89:8620/v1",
            },
        },
    }

    with OUT.open("w") as f:
        f.write("# LOCAL deploy values — generated by scripts/gen-local-values.py\n")
        f.write("# Contains real API keys: DO NOT COMMIT / DO NOT PACKAGE\n")
        f.write("# (gitignored AND excluded by charts/flowspace/.helmignore).\n")
        yaml.safe_dump(values, f, sort_keys=False, default_flow_style=False,
                       allow_unicode=True)

    print(f"wrote {OUT.relative_to(ROOT)} with {len(env)} env vars")
    print(
        "sandbox posture: "
        + ("ON" if sandbox else "OFF")
        + " | network restriction: "
        + ("ON (bwrap)" if network else "OFF (default)")
    )
    if missing:
        print("unset placeholders (left empty, harmless if unused):",
              ", ".join(missing))
    print("embedded config:", ", ".join(sorted(contents)))


if __name__ == "__main__":
    main()
