import { defineConfig, devices } from "@playwright/test";

/** `pnpm test:journey`; what it needs is written in services.ts. */
export default defineConfig({
  testMatch: "*.journey.ts",
  outputDir: "../../test-results/journey",
  workers: 1,
  // Only for a journey that hangs: each step has its own limit in `expect`, and a busy machine is slow with every step right.
  timeout: 180_000,
  expect: { timeout: 15_000 },
  reporter: "list",
  use: {
    ...devices["Desktop Chrome"],
    trace: "retain-on-failure",
  },
});
