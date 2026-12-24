import { defineConfig } from "@playwright/test";

/** `pnpm test:demo`; what it needs is written in stage.ts. */
export default defineConfig({
  testMatch: "*.journey.ts",
  outputDir: "../../test-results/demo",
  workers: 1,
  timeout: 90_000,
  expect: { timeout: 15_000 },
  reporter: "list",
  use: { trace: "retain-on-failure" },
});
