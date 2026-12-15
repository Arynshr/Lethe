# Lethe frontend (Vite SPA)

Dev: `npm ci --ignore-scripts && npm run dev` (127.0.0.1, proxies /v1 to 127.0.0.1:8080).
Release: `npm run build` → `dist/` (no source maps), embedded by the control plane.
Rules: instructions.md §9 / security.md M10. Only `src/api/` touches the network.

## Integration with the control plane
1. Install the locked dependencies with `npm ci --ignore-scripts`.
2. `npm run build` writes `dist/` (the script restores `dist/.gitkeep`); rebuild the Go binary so `embed` picks it up.
3. Dev: run the control plane on `127.0.0.1:8080`, then `npm run dev` (same-origin proxy; no CORS).
Constraints enforced server-side: CSP allows same-origin script/style/connect only, so no inline `<script>`/`style=`
and no external fonts or images; unknown `/v1/*` returns JSON 404; hash routing keeps the SPA fallback trivial.

## Dependency record (SEC-SUP-02)

- `react`, `react-dom`: maintained UI runtime; MIT; two direct runtime packages.
- `vite`, `@vitejs/plugin-react`: maintained static SPA build and React transform; MIT; build-time only.
- `typescript`, `@types/react`, `@types/react-dom`: strict compile-time checking and React declarations; Apache-2.0/MIT; build-time only.
- `eslint`, `typescript-eslint`, `eslint-plugin-security`: maintained TypeScript and security linting required by the project; MIT/Apache-2.0; build-time only.

Direct versions are exact pins. TypeScript remains at 6.0.3 because `typescript-eslint` 8.76.0 declares a `<6.1.0` peer range; TypeScript 7 needs a separate compatibility update.

## Evidence studio UI
- Signed out: `#/` explains the workflow; signed in: `#/overview` shows workspace-wide repair status and 30 days of UTC request activity from `/v1/overview`.
- Named model, dataset, and dataset-version selectors use project-scoped read-only API routes. Repair and drift charts have text or table equivalents; raw worker values and IDs remain available in disclosures.
- Charts are local SVG/CSS. Fonts are bundled locally under `public/fonts/` (see its README). This redesign added no runtime dependencies.
- Open-source dependencies still carry copyright and may include protected trademarks. Check the full lockfile and deployment context before distributing.
