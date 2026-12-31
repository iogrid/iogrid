import type { MetadataRoute } from "next";
import { siteUrl } from "@/lib/hosts";

export const dynamic = "force-dynamic";

/** Search engines and AI assistants may read and cite the public site. */
const AI_CRAWLERS = [
  "GPTBot", "OAI-SearchBot", "ChatGPT-User", "ClaudeBot", "Claude-SearchBot", "Claude-User",
  "PerplexityBot", "Perplexity-User", "Google-Extended", "Applebot", "Applebot-Extended",
  "bingbot", "DuckAssistBot", "Amazonbot", "meta-externalagent", "MistralAI-User", "CCBot",
];
const APP = ["/home", "/macs", "/phones", "/programs", "/show", "/use", "/balance", "/builds", "/you", "/account"];

export default function robots(): MetadataRoute.Robots {
  return {
    rules: [
      { userAgent: "*", allow: "/", disallow: APP },
      { userAgent: AI_CRAWLERS, allow: "/", disallow: APP },
    ],
    sitemap: `${siteUrl()}/sitemap.xml`,
    host: siteUrl(),
  };
}
