import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// Dev: same-origin proxy to the control plane, so CORS is never needed (SEC-API-09). Release: no source maps and no
// inlined assets (CSP img-src 'self' blocks data: URIs), no modulepreload polyfill (SEC-UI-03/04).
export default defineConfig({
  plugins: [react()],
  server: {
    host: "127.0.0.1",
    port: 5173,
    strictPort: true,
    proxy: { "/v1": "http://127.0.0.1:8080" },
  },
  build: { outDir: "dist", emptyOutDir: true, sourcemap: false, assetsInlineLimit: 0, modulePreload: { polyfill: false } },
});
