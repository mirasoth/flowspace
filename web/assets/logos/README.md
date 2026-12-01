# flowspace brand assets

Copied from `mirasoth-assets/logos/brands/flowspace`. These are plain static
assets of the `web/` reference UI — served by whatever static file server hosts
that directory, under `/assets/...`. The Go server does not embed or serve them.

## `logos/` — full brand logo

| File                 | Size / format        | Use                                  |
| -------------------- | -------------------- | ------------------------------------ |
| `flowspace.svg`      | 256×256 viewBox, SVG | Canonical scalable logo; header mark |
| `flowspace-128.png`  | 128×128 PNG          | Small raster                         |
| `flowspace-256.png`  | 256×256 PNG          | Standard raster                      |
| `flowspace-512.png`  | 512×512 PNG          | Large raster                         |
| `flowspace-1024.png` | 1024×1024 PNG        | High-res / retina                    |

`flowspace.svg` is the metadata-free `favicon/favicon.svg` variant (the
`svg/flowspace-nebula.svg` source additionally carries a large C2PA provenance
blob; the artwork is identical).

## `favicon/` — browser / PWA icons

| File                         | Size         | Use                                                   |
| ---------------------------- | ------------ | ----------------------------------------------------- |
| `favicon.svg`                | SVG          | Modern browsers                                       |
| `favicon.ico`                | 16/32/48 ICO | Legacy browsers                                       |
| `favicon-16.png`             | 16×16        | `<link rel=icon sizes=16x16>`                         |
| `favicon-32.png`             | 32×32        | `<link rel=icon sizes=32x32>`                         |
| `favicon-48.png`             | 48×48        | Windows tiles                                         |
| `apple-touch-icon.png`       | 180×180      | iOS home screen                                       |
| `android-chrome-192x192.png` | 192×192      | PWA manifest                                          |
| `android-chrome-512x512.png` | 512×512      | PWA manifest                                          |
| `site.webmanifest`           | JSON         | PWA manifest (icon paths point at `/assets/favicon/`) |

All references are wired in `index.html`; the header logo uses
`/assets/logos/flowspace.svg`.
