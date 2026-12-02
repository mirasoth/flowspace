# flowspace chart — agent config files

These files configure the bundled **flowjet** ACP execution plane when the chart
is installed with `flowjet.config.fromFiles=true` (see the chart README). flowjet
loads `nano.yml` (shared/nano-owned config) and `soothe.yml` (host overlay), and
expands any `${VAR}` placeholders from the pod environment at load time.

## `templates/` — committed, sanitized upstream templates

`nano.yml`, `soothe.yml`, `daemon.yml` are the canonical config templates copied
verbatim from the sibling `soothe` project's `config/templates/` directory (the
`../soothe` repo next to `flowspace`). They contain **only `${VAR}` placeholders**
(no real credentials or personal accounts), so they are safe to commit and are
included in packaged charts. Use them as the starting point / reference for a
fresh config, and to see every supported key.

> These are upstream *soothe* templates, not a drop-in runtime config for the
> bundled flowjet image (which loads its own `soothe` / `soothe_nano` schema and
> expects `OPENAI_API_KEY`-style vars). They are committed reference material.

## Where the real local config lives

**Do NOT copy your real `~/.flowjet/config/*.yml` into this directory.** Helm
does not read `.gitignore` — anything left here would be bundled into a
distributable `helm package` `.tgz`. The chart's `.helmignore` excludes
`config/*.yml`, `values.local.yaml`, and `*.local.yaml` so no packaged chart can
ever carry real keys, personal notification addresses, or internal endpoints.

Instead, `scripts/gen-local-values.py` reads `~/.flowjet/config/{nano.yml,soothe.yml}`
and **embeds their contents** into a generated `charts/flowspace/values.local.yaml`
as `flowjet.config.nanoContent` / `sootheContent` literal blocks, together with
every `${VAR}` value from your shell env (`flowjet.config.env`). That file is
gitignored **and** `.helmignore`d. `helm -f values.local.yaml` reads it directly
from disk (bypassing `.helmignore`), so local installs work while packaged charts
stay clean. You can also pass the contents directly with `--set-file`.

The generator adapts the macOS desktop config for Linux: `security.sandbox`
becomes `enabled: true`, `linux_tier: landlock`, with no `network` policy
(file isolation on, egress unchanged). `FLOWSPACE_FLOWJET_NETWORK=1` selects
bwrap; `FLOWSPACE_FLOWJET_SANDBOX=0` disables the sandbox. The source file is
untouched. Both `nanoContent` and `sootheContent` must be non-empty when
`fromFiles=true` — the chart fails the render otherwise, because an empty
`nano.yml` loads no providers and every turn dies with
`litellm ... Missing credentials ... OPENAI_API_KEY`.

A fresh clone has no local values file; run the generator (or use `--set-file`)
to supply your local config, or start from the committed `templates/`.
