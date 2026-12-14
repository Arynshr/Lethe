# Lethe frontend (Vite SPA)

Dev: `npm ci --ignore-scripts && npm run dev` (127.0.0.1, proxies /v1 to 127.0.0.1:8080).
Release: `npm run build` → `dist/` (no source maps), embedded by the control plane.
Rules: instructions.md §9 / security.md M10. Only `src/api/` touches the network.

## Integration with the control plane (after the Phase 3 update package)
1. Apply the Phase 3 package, then drop this `frontend/` over the repo's `frontend/` (keep `embed.go` and `dist/.gitkeep`).
2. Install dependencies online with exact pins (`npm install --save-exact ...`), then `npm ci --ignore-scripts` in CI.
3. `npm run build` writes `dist/` (the script restores `dist/.gitkeep`); rebuild the Go binary so `embed` picks it up.
4. Dev: run the control plane on `127.0.0.1:8080`, then `npm run dev` (same-origin proxy; no CORS).
Constraints enforced server-side: CSP allows same-origin script/style/connect only, so no inline `<script>`/`style=`
and no external fonts or images; unknown `/v1/*` returns JSON 404; hash routing keeps the SPA fallback trivial.

## Dependency record (SEC-SUP-02)

- `react`, `react-dom`: maintained UI runtime; MIT; two direct runtime packages.
- `vite`, `@vitejs/plugin-react`: maintained static SPA build and React transform; MIT; build-time only.
- `typescript`, `@types/react`, `@types/react-dom`: strict compile-time checking and React declarations; Apache-2.0/MIT; build-time only.
- `eslint`, `typescript-eslint`, `eslint-plugin-security`: maintained TypeScript and security linting required by the project; MIT/Apache-2.0; build-time only.

Names and release dates were checked against the official npm registry on 2026-11-24. All direct versions are exact pins and were published no later than the 2026-11-10 cutoff. TypeScript 6.0.3 is the newest eligible release within `typescript-eslint`'s declared `<6.1.0` peer range.

## Evidence studio UI
- Signed out: `#/` explains the workflow; signed in: `#/overview` shows workspace-wide repair status and 30 days of UTC request activity from `/v1/overview`.
- Named model, dataset, and dataset-version selectors use project-scoped read-only API routes. Repair and drift charts have text or table equivalents; raw worker values and IDs remain available in disclosures.
- Charts are local SVG/CSS. Fonts are bundled locally under `public/fonts/` (see its README). This redesign added no runtime dependencies.
- Open-source dependencies still carry copyright and may include protected trademarks. Check the full lockfile and deployment context before distributing.
