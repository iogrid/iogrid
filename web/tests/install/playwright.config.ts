import { defineConfig } from "@playwright/test";

/** `pnpm test:install`; what it needs is written in stage.ts. */
export default defineConfig({
  testMatch: "*.journey.ts",
  outputDir: "../../test-results/install",
  workers: 1,
  timeout: 60_000,
  expect: { timeout: 15_000 },
  reporter: "list",
  // The certificate of the stage is made for this run.
  use: { channel: "chromium", ignoreHTTPSErrors: true, trace: "retain-on-failure" },
});
