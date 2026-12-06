import { defineConfig } from "@playwright/test";

// Real-stack E4 exit gate: embedded UI on the control plane, real worker, real Postgres (spec_upgrade §10 E4).
export default defineConfig({
  testDir: "./e2e",
  testMatch: /mvp-flow\.spec\.ts/,
  timeout: 15 * 60_000,
  workers: 1,
  retries: 0,
  use: { baseURL: process.env.LETHE_UI_URL ?? "http://127.0.0.1:8080", trace: "retain-on-failure" },
});
