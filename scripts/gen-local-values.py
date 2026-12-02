#!/usr/bin/env python3
"""Generate charts/flowspace/values.local.yaml for a local k8s deploy.

Reads ~/.flowjet/config/{nano.yml,soothe.yml} and writes a gitignored (and
.helmignored) values.local.yaml that:

  * enables flowjet.config.fromFiles and embeds BOTH config files as multi-line
    values (nanoContent / sootheContent), so no config file needs to live inside
    the chart directory and no real config ever ships in a packaged chart .tgz.
    The macOS dev config's sandbox block is adapted for the Linux container
    (see _adapt_for_container) — the desktop source file is never modified,
  * fills every ${VAR} placeholder referenced by those files from the current
    shell environment (real API keys stay out of git and out of chart packages),
  * pins the locally-built flowspace-server:local image and the cached
    dependency images for a colima/k3s docker-runtime cluster,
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


class LiteralStr(str):
    """Marker so PyYAML dumps the value as a literal block (|)."""


def _literal_representer(dumper: yaml.SafeDumper, data: LiteralStr):
    return dumper.represent_scalar("tag:yaml.org,2002:str", data, style="|")


yaml.add_representer(LiteralStr, _literal_representer, Dumper=yaml.SafeDumper)


def _adapt_for_container(nano: str) -> str:
    """Adapt the macOS desktop dev config for the Linux k8s container.

    ~/.flowjet/config/nano.yml develops against macOS Seatbelt (os_sandbox with
    an explicit ``network:`` block). In the Linux container the os_sandbox
    backend probes bwrap first (installed in the flowjet base image); bwrap's
    ``--unshare-net`` creates a loopback-only netns that CANNOT enforce an
    explicit network policy — passing a ``network:`` key raises
    OsSandboxConfigError at session open.

    This function:
      * keeps ``sandbox.enabled: true`` (bwrap IS available in the image),
      * adds ``linux_tier: auto`` + ``allow_degraded: true`` so the backend
        probes bwrap first, then falls back to Landlock (file-access denial
        only) if user namespaces are blocked by the container runtime,
      * removes the ``network:`` block entirely (bwrap/Landlock reject it;
        the tier default applies — bwrap = loopback-only netns, Landlock =
        uncontrolled).

    The desktop source file is never modified (only the embedded copy).
    """
    # Replace the entire os_sandbox block: keep enabled=true, strip network,
    # add linux_tier + allow_degraded for the container path.
    fixed = re.sub(
        r"(^sandbox:[ \t]*\n(?:(?:[ \t]+).*\n)*?)([ \t]+os_sandbox:[ \t]*\n)"
        r"(?:(?:[ \t]+).*\n)*?(?=^[^ \t]|\Z)",
        lambda m: _replace_os_sandbox_block(m),
        nano,
        count=1,
        flags=re.M,
    )
    if fixed == nano:
        print("note: no sandbox block found to adapt; embedded config used as-is")
    return fixed


def _replace_os_sandbox_block(match: re.Match) -> str:
    """Rebuild the sandbox block for the Linux container."""
    header = match.group(1)  # sandbox:\n  enabled: true\n  backend:\n    type: os_sandbox\n
    # Extract enabled value
    enabled_m = re.search(r"enabled:[ \t]*(\w+)", header)
    enabled = enabled_m.group(1) if enabled_m else "true"
    return (
        f"sandbox:\n"
        f"  enabled: {enabled}\n"
        f"  backend:\n"
        f"    type: os_sandbox\n"
        f"    os_sandbox:\n"
        f"      linux_tier: auto\n"
        f"      allow_degraded: true\n"
    )


def main() -> None:
    contents: dict[str, str] = {}
    for name in ("nano.yml", "soothe.yml"):
        src = CONFIG_SRC / name
        if not src.is_file():
            raise SystemExit(f"missing {src}")
        contents[name] = src.read_text()
    contents["nano.yml"] = _adapt_for_container(contents["nano.yml"])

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
    if missing:
        print("unset placeholders (left empty, harmless if unused):",
              ", ".join(missing))
    print("embedded config:", ", ".join(sorted(contents)))


if __name__ == "__main__":
    main()
