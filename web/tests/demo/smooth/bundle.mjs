/** node bundle.mjs <folder>: puts the page of the measuring stand there, as one file. */
import { fileURLToPath } from "node:url";

import { build } from "vite";

await build({
  configFile: false,
  logLevel: "warn",
  resolve: { alias: { "@": fileURLToPath(new URL("../../../src", import.meta.url)) } },
  build: {
    outDir: process.argv[2],
    emptyOutDir: false,
    minify: false,
    lib: { entry: fileURLToPath(new URL("page.ts", import.meta.url)), formats: ["iife"], name: "stand", fileName: () => "lab.js" },
  },
});
