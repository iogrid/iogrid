/**
 * Canonical workload categories the provider can opt into. The slugs
 * MUST match what providers-svc emits in AuditEvent.category and what
 * the CategoryOptIn proto stores. Keep this list in sync with
 * docs/CATEGORIES.md.
 */
export interface Category {
  slug: string;
  label: string;
  description: string;
}

export const CATEGORIES: Category[] = [
  {
    slug: "e_commerce",
    label: "E-commerce price intelligence",
    description:
      "Track competitor pricing for clothing, electronics, travel and groceries.",
  },
  {
    slug: "seo",
    label: "SEO rank monitoring",
    description:
      "Serp scrapers checking organic + paid result positions per market.",
  },
  {
    slug: "ad_verification",
    label: "Ad verification",
    description:
      "Confirm display + video ads render correctly across countries and devices.",
  },
  {
    slug: "brand_protection",
    label: "Brand protection",
    description:
      "Detect counterfeit marketplaces, phishing domains, and stolen IP.",
  },
  {
    slug: "market_research",
    label: "Market research",
    description: "Survey local listings (rentals, jobs, automotive) at scale.",
  },
  {
    slug: "academic",
    label: "Academic research",
    description:
      "University corpus collection — published datasets, news archives.",
  },
  {
    slug: "ai_training",
    label: "AI training data",
    description:
      "Crawl public-web pages for ML training. Robots.txt is always honoured.",
  },
  {
    slug: "qa_uptime",
    label: "QA + uptime monitoring",
    description:
      "Synthetic checks that customer-facing sites work from real residential IPs.",
  },
];

export function findCategory(slug: string): Category | undefined {
  return CATEGORIES.find((c) => c.slug === slug);
}
