import type { MetadataRoute } from "next";

/** Search engines and AI assistants may read and cite the public site. */
const AI_CRAWLERS = [
  "GPTBot", "OAI-SearchBot", "ChatGPT-User", "ClaudeBot", "Claude-SearchBot", "Claude-User",
  "PerplexityBot", "Perplexity-User", "Google-Extended", "Applebot", "Applebot-Extended",
  "bingbot", "DuckAssistBot", "Amazonbot", "meta-externalagent", "MistralAI-User", "CCBot",
];
const APP = ["/provider", "/customer", "/account", "/onboard", "/welcome"];

export default function robots(): MetadataRoute.Robots {
  return {
    rules: [
      { userAgent: "*", allow: "/", disallow: APP },
      { userAgent: AI_CRAWLERS, allow: "/", disallow: APP },
    ],
    sitemap: "https://iogrid.org/sitemap.xml",
    host: "https://iogrid.org",
  };
}
