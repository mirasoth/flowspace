#!/usr/bin/env python3
"""Generate server/charts/flowspace/values.local.yaml for a local k8s deploy.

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
    dependency images for a colima/k3s docker-runtime cluster.

The generated values.local.yaml contains real API keys — it is gitignored AND
excluded by server/charts/flowspace/.helmignore. Never commit or package it.
`helm -f` reads it directly from disk (bypassing .helmignore), so local installs
work.

Usage (from the repository root; the Docker build context is server/):
    python3 scripts/gen-local-values.py
    docker build -t flowspace-server:local -f server/Dockerfile server
    helm upgrade --install flowspace ./server/charts/flowspace -n flowspace \
      --create-namespace -f ./server/charts/flowspace/values.local.yaml --wait
"""
from __future__ import annotations

import os
import re
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
CHART = ROOT / "server" / "charts" / "flowspace"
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
    a `network:` block the config itself documents as macOS-only). In the Linux
    container there is no usable bwrap/Landlock tier, so `sandbox.enabled: true`
    makes flowjet raise OsSandboxCapabilityError while opening EVERY agent
    session — before any LLM call. Disable just that top-level flag; keep all
    providers, router profiles, classifier, observability, etc. untouched.
    The desktop source file is never modified (only the embedded copy).
    """
    fixed, count = re.subn(
        r"(^sandbox:[ \t]*\n[ \t]+enabled:[ \t]*)true\b",
        r"\g<1>false",
        nano,
        count=1,
        flags=re.M,
    )
    if count == 0:
        print("note: no sandbox.enabled=true found; embedded config used as-is")
    return fixed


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
    }

    with OUT.open("w") as f:
        f.write("# LOCAL deploy values — generated by scripts/gen-local-values.py\n")
        f.write("# Contains real API keys: DO NOT COMMIT / DO NOT PACKAGE\n")
        f.write("# (gitignored AND excluded by server/charts/flowspace/.helmignore).\n")
        yaml.safe_dump(values, f, sort_keys=False, default_flow_style=False,
                       allow_unicode=True)

    print(f"wrote {OUT.relative_to(ROOT)} with {len(env)} env vars")
    if missing:
        print("unset placeholders (left empty, harmless if unused):",
              ", ".join(missing))
    print("embedded config:", ", ".join(sorted(contents)))


if __name__ == "__main__":
    main()
