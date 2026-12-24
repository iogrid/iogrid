import { existsSync } from "node:fs";
import path from "node:path";

import type { NextConfig } from "next";

// web/ is a member of the pnpm workspace, which keeps the packages in the folder
// above. It also has a lockfile of its own, for its image, and Next takes the
// folder of the nearest one as the root: the standalone server then comes without
// its packages. In the image web/ stands alone and is the root itself.
const above = path.join(__dirname, "..");
const root = existsSync(path.join(above, "pnpm-workspace.yaml")) ? above : __dirname;

const nextConfig: NextConfig = {
  reactStrictMode: true,
  typedRoutes: true,
  // Permanent redirects for the /provide → /provider rename done in EPIC #422
  // (the "Provider" persona virtual app got a singular noun to match
  // /customer / /vpn / /account). Any external link that still says
  // /provide/* keeps working.
  async redirects() {
    return [
      { source: "/provide", destination: "/provider", permanent: true },
      { source: "/provide/:path*", destination: "/provider/:path*", permanent: true },
      // Links with a code in them, from before #859.
      { source: "/onboard/:path+", destination: "/onboard", permanent: true },
    ];
  },
  // i18n is configured at the routing layer via the App Router middleware
  // (Next.js 15 App Router uses route segments, not the legacy `i18n` config).
  // Supported locales: en, es, pt, de, fr, it, tr.
  // See: src/middleware.ts and src/i18n/config.ts.
  output: "standalone",
  outputFileTracingRoot: root,
  // The Solana wallet-adapter family ships ESM-only modules that
  // depend on each other through bare `*.mjs` entrypoints. Next.js 15
  // transpiles them when listed here, otherwise the standalone build
  // fails with "Cannot use import statement outside a module".
  transpilePackages: [
    "@solana/wallet-adapter-base",
    "@solana/wallet-adapter-phantom",
    "@solana/wallet-adapter-react",
    "@solana/wallet-adapter-react-ui",
    "@solana/wallet-adapter-solflare",
    "@solana/wallet-adapter-trust",
  ],
};

export default nextConfig;
