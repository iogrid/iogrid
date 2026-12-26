import type { NextConfig } from "next";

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
      // Placeholders of May 2026 that said other things than these pages.
      { source: "/legal/tos", destination: "/terms", permanent: true },
      { source: "/legal/aup", destination: "/terms#use", permanent: true },
      { source: "/legal/privacy", destination: "/privacy", permanent: true },
      // The public pages until December 2026.
      { source: "/customers", destination: "/", permanent: true },
      { source: "/signed-out", destination: "/", permanent: true },
      { source: "/pricing", destination: "/prices", permanent: true },
      { source: "/beta", destination: "/ask", permanent: true },
      { source: "/status", destination: "/help", permanent: true },
      { source: "/security", destination: "/help#security", permanent: true },
      { source: "/account/verify-request", destination: "/in?type=email", permanent: false },
      ...["/docs", "/blog", "/token", "/transparency", "/about"].map((source) => ({ source, destination: "/today", permanent: true })),
      // What is not open yet gets its page back when it opens.
      { source: "/vpn", destination: "/soon/vpn", permanent: false },
      { source: "/proxy", destination: "/soon/home", permanent: false },
      { source: "/compute", destination: "/soon/box", permanent: false },
      { source: "/gpu", destination: "/soon/gpu", permanent: false },
      { source: "/ios-build", destination: "/today", permanent: false },
    ];
  },
  // i18n is configured at the routing layer via the App Router middleware
  // (Next.js 15 App Router uses route segments, not the legacy `i18n` config).
  // Supported locales: en, es, pt, de, fr, it, tr.
  // See: src/middleware.ts and src/i18n/config.ts.
  output: "standalone",
  outputFileTracingRoot: __dirname,
  // Stays a package of its own in the image, for sign-in-link.cjs.
  serverExternalPackages: ["postgres"],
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
