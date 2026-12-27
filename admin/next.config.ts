import type { NextConfig } from "next";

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
  outputFileTracingRoot: __dirname,
  // The addresses from before the page Today: they stand in mails, bookmarks and the runbook.
  redirects: async () =>
    [
      ["/alarms", "/"],
      ["/asked", "/people/asked"],
      ["/providers", "/people/macs"],
      ["/credit", "/people/balances"],
    ].map(([source, destination]) => ({ source: source!, destination: destination!, permanent: false })),
};

export default nextConfig;
