import { ALL_PRODUCTS, PRODUCTS } from "@/content/products";
import type { MetadataRoute } from "next";
import { siteUrl } from "@/lib/hosts";

export const dynamic = "force-dynamic";

/** The public marketing pages. App routes (/provider, /customer, ...) are not listed. */
const PAGES: [string, number][] = [
  ["", 1], [PRODUCTS.phones.page, 0.9], ["/providers", 0.9], ["/pricing", 0.9],
  ...ALL_PRODUCTS.filter((p) => p !== PRODUCTS.phones).map(
    (p): [string, number] => [p.page, "price" in p ? 0.8 : 0.3],
  ),
  ["/vpn", 0.8],
  ["/token", 0.7], ["/install", 0.7], ["/about", 0.6], ["/security", 0.6],
  ["/transparency", 0.5], ["/status", 0.4], ["/blog", 0.5], ["/docs", 0.5],
  ["/privacy", 0.3], ["/terms", 0.3],
  ["/legal/mobile-eula", 0.2], ["/legal/mobile-privacy", 0.2],
];

export default function sitemap(): MetadataRoute.Sitemap {
  const lastModified = new Date();
  return PAGES.map(([path, priority]) => ({
    url: `${siteUrl()}${path}`,
    lastModified,
    changeFrequency: "weekly",
    priority,
  }));
}
