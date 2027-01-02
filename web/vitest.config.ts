import { defineConfig } from "vitest/config";
import path from "node:path";

export default defineConfig({
  // Vitest transforms TS/TSX via esbuild. Force the automatic JSX
  // runtime so test files don't need an explicit `import React`. This
  // mirrors how Next.js compiles JSX in the app.
  esbuild: {
    jsx: "automatic",
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test/setup.ts"],
    // A test that hangs ends here. Five seconds are too few for a long one on a busy machine.
    testTimeout: 20_000,
    hookTimeout: 30_000,
    include: ["src/**/*.test.{ts,tsx}"],
    exclude: ["tests/**", "node_modules/**", ".next/**"],
    // The first imports "next/server", which only a bundler finds; the wallet imports the
    // default export of its SDK as a bundler gives it.
    server: { deps: { inline: ["next-auth", /solflare/] } },
  },
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
});
