import { existsSync } from "node:fs";
import path from "node:path";

import type { NextConfig } from "next";

// Same reason as in web/next.config.ts: a member of the workspace with a lock
// file of its own; in the image it stands alone.
const above = path.join(__dirname, "..");
const root = existsSync(path.join(above, "pnpm-workspace.yaml")) ? above : __dirname;

/**
 * admin/ — independent Next.js 15 management console for admin.iogrid.org
 * (EPIC #422 Phase 1).
 *
 * No Solana wallet adapter transpile entries — the admin console does NOT
 * render the provider/customer wallet flows, those live in web/. Keeping
 * the bundle slim is part of the strict-separation invariant.
 */
const nextConfig: NextConfig = {
  reactStrictMode: true,
  typedRoutes: true,
  output: "standalone",
  outputFileTracingRoot: root,
};

export default nextConfig;
