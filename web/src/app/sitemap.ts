import type { MetadataRoute } from "next";
import { siteUrl } from "@/lib/hosts";
import { notOpenYet } from "@/lib/soon";

export const dynamic = "force-dynamic";

/** The public pages. What is behind the sign-in is not listed. */
const pages = (): [string, number][] => [
  ["", 1], ["/phone", 0.9], ["/prices", 0.9], ["/today", 0.8], ["/ask", 0.8], ["/help", 0.6],
  ["/providers", 0.7], ["/install", 0.6],
  ...notOpenYet().map((key): [string, number] => [`/soon/${key}`, 0.3]),
  ["/privacy", 0.3], ["/terms", 0.3],
  ["/legal/mobile-eula", 0.2], ["/legal/mobile-privacy", 0.2], ["/vpn/delete", 0.2],
];

export default function sitemap(): MetadataRoute.Sitemap {
  const lastModified = new Date();
  return pages().map(([path, priority]) => ({
    url: `${siteUrl()}${path}`,
    lastModified,
    changeFrequency: "weekly",
    priority,
  }));
}
