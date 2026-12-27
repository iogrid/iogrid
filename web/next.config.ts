import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  reactStrictMode: true,
  typedRoutes: true,
  // Every address that has ever been sent to somebody goes on working.
  async redirects() {
    return [
      // The two sides, until December 2026. What stands behind "?" and "#" goes along: Ping still
      // sends buyers to /customer/billing. Not yet with a 308: a browser keeps that, and whoever has it would
      // find nothing if this website had to go back to the version before.
      ...Object.entries({
        "/start": "/home",
        "/welcome": "/home",
        "/customer": "/home",
        "/customer/phones": "/phones",
        "/customer/billing": "/balance",
        "/customer/usage": "/balance",
        "/balance/used": "/balance",
        "/customer/api-keys": "/builds",
        "/customer/workloads": "/today",
        "/:side(provide|provider)": "/home",
        "/:side(provide|provider)/earnings": "/balance/earned",
        "/:side(provide|provider)/audit": "/macs/reports",
        "/:side(provide|provider)/:rest+": "/macs",
        // The installers and the program name it as the place where the line is.
        "/onboard/:rest*": "/macs/new/get",
        "/account/wallets": "/balance/earned#wallet",
        "/balance/wallets": "/balance/earned#wallet",
        "/account/identifiers": "/you#identifiers",
        "/account/sessions": "/you#sessions",
        "/account/notifications": "/you#mails",
        "/account/danger-zone": "/you",
        // The outside, until December 2026.
        "/customers": "/",
        "/signed-out": "/",
        "/pricing": "/prices",
        "/beta": "/ask",
        "/status/:rest*": "/help",
        "/security": "/help#security",
        "/:old(docs|blog|token|transparency|about)": "/today",
        "/account/verify-request": "/in?type=email",
        // What is not open yet gets its page back when it opens.
        "/vpn": "/soon/vpn",
        "/vpn/upgrade": "/soon/vpn",
        "/proxy": "/soon/home",
        "/compute": "/soon/box",
        "/gpu": "/soon/gpu",
        "/ios-build": "/today",
        // It is open: such a Mac runs Android phones.
        "/soon/small": "/macs/new/small",
      }).map(([source, destination]) => ({ source, destination, permanent: false })),
      // Short enough to type at the computer, for whoever has the page on his phone.
      { source: "/:at(mac|pc)", destination: "/macs/new/get", permanent: false },
      // Its keys are made where all keys are. Not for good: the VPN gets a page of its own when it opens.
      { source: "/customer/vpn", destination: "/builds", permanent: false },
      // Placeholders of May 2026 that said other things than these pages.
      { source: "/legal/tos", destination: "/terms", permanent: true },
      { source: "/legal/aup", destination: "/terms#use", permanent: true },
      { source: "/legal/privacy", destination: "/privacy", permanent: true },
      { source: "/legal", destination: "/terms", permanent: true },
      // The program for the iPhone opens this one.
      { source: "/legal/mobile-terms", destination: "/legal/mobile-eula", permanent: true },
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
