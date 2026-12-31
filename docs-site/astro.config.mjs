// astro.config.mjs — docs.iogrid.org
//
// Starlight (Astro) was chosen over Mintlify because:
//   - Mintlify ties to their hosted SaaS (search, analytics) — we want a fully
//     static deploy behind our own nginx, no third-party runtime dependency.
//   - Starlight ships pure static HTML + a built-in Pagefind search index
//     (client-side WASM, no backend), which matches how marketing/ already
//     deploys (multi-stage Dockerfile -> nginx:alpine).
//   - MIT-licensed, OSS, easy MDX, Astro's island architecture keeps JS tiny.
//
// No reference pages are made from ../proto/gen/openapi/iogrid.yaml: nearly every call in it
// answers 404 today, and these pages describe only what a reader can use.

import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));

// Brand tokens — single source of truth in ../brand/tokens.
// Imported via static JSON to avoid runtime Tailwind dependency (Starlight has its
// own CSS pipeline; we only need the primary brand colours mapped).
const colorsTokensPath = path.resolve(__dirname, "../brand/tokens/colors.json");
const colors = JSON.parse(fs.readFileSync(colorsTokensPath, "utf8"));

const SITE_URL = process.env.SITE_URL ?? "https://docs.iogrid.org";

export default defineConfig({
  site: SITE_URL,
  outDir: "./dist",
  trailingSlash: "always",
  integrations: [
    starlight({
      title: "iogrid docs",
      description:
        "How to use ioGrid: builds of iPhone and Android apps, phones in the browser, speech and a VPN app, by invitation, and how to share a computer.",
      logo: {
        src: "./src/assets/logo.svg",
        replacesTitle: false,
      },
      favicon: "/favicon.svg",
      head: [
        {
          tag: "meta",
          attrs: { name: "theme-color", content: colors.primary["500"].value },
        },
        {
          tag: "link",
          attrs: { rel: "canonical", href: SITE_URL },
        },
        {
          tag: "meta",
          attrs: {
            property: "og:image",
            content: `${SITE_URL}/og-default.png`,
          },
        },
        {
          tag: "meta",
          attrs: { name: "twitter:card", content: "summary_large_image" },
        },
        // JSON-LD organization schema (issue #113 — SEO baseline).
        {
          tag: "script",
          attrs: { type: "application/ld+json" },
          content: JSON.stringify({
            "@context": "https://schema.org",
            "@type": "Organization",
            name: "iogrid",
            url: "https://iogrid.org",
            logo: "https://iogrid.org/logo.svg",
            sameAs: [
              "https://github.com/iogrid/iogrid",
              "https://twitter.com/iogrid",
            ],
          }),
        },
      ],
      social: [
        {
          icon: "github",
          label: "GitHub",
          href: "https://github.com/iogrid/iogrid",
        },
      ],
      editLink: {
        baseUrl:
          "https://github.com/iogrid/iogrid/edit/main/docs-site/src/content/docs/",
      },
      lastUpdated: true,
      pagination: true,
      customCss: ["./src/styles/brand.css"],
      sidebar: [
        {
          label: "Welcome",
          items: [
            { label: "What is ioGrid?", link: "/" },
            { label: "Quickstart (customers)", link: "/getting-started/quickstart/" },
            {
              label: "Quickstart (providers)",
              link: "/getting-started/provider-quickstart/",
            },
          ],
        },
        {
          label: "Concepts",
          items: [
            { label: "How ioGrid works", link: "/concepts/overview/" },
            { label: "Workload types", link: "/concepts/workloads/" },
            { label: "The people who share", link: "/concepts/providers/" },
            { label: "What the owner sees", link: "/concepts/transparency/" },
            { label: "$GRID", link: "/concepts/tokenomics/" },
          ],
        },
        {
          label: "Workloads",
          items: [
            { label: "Builds", link: "/workloads/ios-build/" },
            { label: "Residential proxy (not open yet)", link: "/workloads/proxy/" },
            { label: "Containers (not open yet)", link: "/workloads/compute/" },
            { label: "AI models (not open yet)", link: "/workloads/gpu/" },
          ],
        },
        {
          label: "API",
          items: [{ label: "Overview", link: "/api/overview/" }],
        },
        {
          label: "SDKs",
          items: [
            { label: "TypeScript", link: "/sdks/typescript/" },
            { label: "Python", link: "/sdks/python/" },
            { label: "Go", link: "/sdks/go/" },
            { label: "Java", link: "/sdks/java/" },
          ],
        },
        {
          label: "Prices and payouts",
          items: [
            { label: "Prices", link: "/billing/plans/" },
            { label: "Provider payouts", link: "/billing/payouts/" },
          ],
        },
        {
          label: "Security",
          items: [
            { label: "Privacy", link: "/security/privacy/" },
            { label: "Safety and rules", link: "/security/anti-abuse/" },
          ],
        },
        {
          label: "Legal",
          items: [
            { label: "Terms", link: "/legal/tos/" },
            { label: "What you may not do", link: "/legal/aup/" },
            { label: "Privacy policy", link: "/legal/privacy/" },
          ],
        },
      ],
    }),
  ],
});
