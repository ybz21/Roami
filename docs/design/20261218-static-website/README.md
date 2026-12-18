<!-- design-summary: Static product website on GitHub Pages, bilingual, built from site/ and docs screenshots. -->
# Static website (GitHub Pages)

Product landing page for Roami, published at <https://ybz21.github.io/Roami/>.

## Layout

| Path | Purpose |
|---|---|
| `site/index.html` | Single landing page: hero + install command, features, tour, three-step setup, Android app, brand story |
| `site/style.css` | Styles; colors, radius and spacing mirror `frontend/src/styles/tokens.css` |
| `site/main.js` | English/Chinese toggle (`?lang=zh`, saved choice, browser language), copy button, pointer gating for hover |
| `site/build.sh` | Assembles `_site/`; images are copied from `docs/assets` and `docs/screenshots/current`, so README screenshots stay the single source |
| `.github/workflows/pages.yml` | Builds and deploys to GitHub Pages on pushes to `main` touching the site or screenshots, or manually |

Preview locally: `bash site/build.sh /tmp/roami-site` and open `/tmp/roami-site/index.html`.

## Enabling Pages

The workflow calls `configure-pages` with `enablement: true`. If the repository token cannot
enable Pages, set **Settings → Pages → Source: GitHub Actions** once, then re-run the workflow.

## Acceptance

Headless Chromium at 1280/1920/3440 CSS px and a 390 px phone viewport (Chinese):

![Desktop 1280](desktop-1280.webp)

![Phone, Chinese](phone-zh.webp)
