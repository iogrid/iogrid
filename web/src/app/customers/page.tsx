import type { Metadata } from "next";
import Link from "next/link";
import {
  ALL_PRODUCTS,
  CLOSED,
  PRODUCTS,
  TEST_NETWORK,
  label,
  type Product,
} from "@/content/products";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "For customers — residential proxy by the byte",
  description:
    "Buy residential SOCKS5 proxy by the byte. Per-byte transparency. No long-term contracts.",
};

// /customers marketing page (Refs #460).
// Sister surface to /providers (which targets people sharing their PC).
// This targets the enterprise buyers. What is on sale, and what is not yet,
// comes from content/products.ts.

const STEPS = [
  {
    title: "Mint an API key",
    body: `${CLOSED} Name your workspace, mint a key.`,
  },
  {
    title: "Wire one of four SDKs",
    body: "TypeScript, Python, Go, or Java. Each SDK speaks Connect-RPC; the same proto contract works from curl too. Self-serve docs include a 10-line proxy quickstart and a working vCard-enrich example.",
  },
  {
    title: "Pay only for what you use",
    body: "Stripe handles cards; \$GRID on-chain handles crypto. Metered per byte. Cancel any time — no annual contracts, no minimums.",
  },
];

const FAQ = [
  {
    q: "How is this not Bright Data / Oxylabs?",
    a: "Two differences. (1) Per-byte transparency — every provider sees the bytes they relayed, you see the bytes you spent, the audit trail is on-chain. (2) Open SDKs, no salesperson — mint a key and start in 60 seconds.",
  },
  {
    q: "What about the abuse layer?",
    a: "Default-deny on top-1000 sensitive categories (NCMEC PhotoDNA, Google Safe Browsing, PhishTank). Customers can block per-destination, per-category, per-country at the API layer. Every block is logged + auditable. We do NOT relay traffic we cannot prove is legal.",
  },
  {
    q: "Pricing in one line?",
    a: `${PRODUCTS.proxy.price} for the residential proxy.`,
  },
];

export default function CustomersPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="For customers"
        title="Residential proxy, paid by the byte."
        subtitle="One API key. Four SDKs. Pay only for what you ship."
      />

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What you can buy
          </h2>
          <ProductList
            products={ALL_PRODUCTS.filter((p) => p.state === "available")}
          />
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            By invitation
          </h2>
          <ProductList
            products={ALL_PRODUCTS.filter((p) => p.state === "by invitation")}
          />
          <p className="mt-6 text-sm text-muted-foreground">{TEST_NETWORK}</p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What we are working on
          </h2>
          <ProductList
            products={ALL_PRODUCTS.filter((p) => p.state === "planned")}
          />
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            How to start
          </h2>
          <dl className="mt-8 space-y-6">
            {STEPS.map((s) => (
              <div key={s.title}>
                <dt className="text-base font-semibold text-foreground">
                  {s.title}
                </dt>
                <dd className="mt-2 text-sm leading-relaxed text-muted-foreground">
                  {s.body}
                </dd>
              </div>
            ))}
          </dl>
          <div className="mt-8 flex flex-wrap gap-3">
            <Link
              href="/account"
              className="inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
            >
              Mint an API key
            </Link>
            <Link
              href="/docs"
              className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
            >
              Read the docs
            </Link>
          </div>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            FAQ
          </h2>
          <dl className="mt-8 space-y-8">
            {FAQ.map((row) => (
              <div key={row.q}>
                <dt className="text-base font-semibold text-foreground">
                  {row.q}
                </dt>
                <dd className="mt-2 text-sm leading-relaxed text-muted-foreground">
                  {row.a}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      </section>
    </MarketingShell>
  );
}

function ProductList({ products }: { products: Product[] }) {
  return (
    <div className="mt-8 grid gap-8 md:grid-cols-3">
      {products.map((p) => (
        <div key={p.page} className="space-y-3">
          <h3 className="text-base font-semibold text-foreground">
            <Link href={p.page} className="underline-offset-2 hover:underline">
              {label(p)}
            </Link>
          </h3>
          <p className="text-sm leading-relaxed text-muted-foreground">
            {p.summary}
            {p.state === "planned" ? null : ` ${p.price}.`}
          </p>
        </div>
      ))}
    </div>
  );
}
