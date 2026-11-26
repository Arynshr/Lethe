# Exception 0002 — first-party web fonts in the SPA

- **Rule:** SEC-UI-03 (no third-party fonts), SEC-SUP-02 (new assets need justification)
- **Justification:** Brand typography for the redesigned UI (landing and console).
- **Scope:** Two vendored OFL WOFF2 files under `frontend/public/fonts/`, served same-origin. No npm dependency, no CDN, no CSS `@import`.
- **Risk:** Font parsing surface in the browser; licence obligations; supply-chain provenance of the files.
- **Compensating controls:** CSP unchanged (`font-src 'self'`); file hashes and source recorded in the PR; fallback system stack; `dist` scan still applies; no source maps.
- **Owner:** frontend maintainer
- **Approved by:** project owner (approval supplied with the frontend integration request)
- **Approved on:** 2026-11-25
- **Expires:** 2027-02-23 (≤ 90 days; CI fails after this date)
