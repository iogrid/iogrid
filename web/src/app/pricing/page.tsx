import type { Metadata } from "next";
import Link from "next/link";
import {
  ALL_PRODUCTS,
  CLOSED,
  GRID_PRICE,
  PRODUCTS,
  TEST_NETWORK,
  type Product,
} from "@/content/products";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "Pricing — residential proxy by the gigabyte",
  description: `Residential proxy at ${PRODUCTS.proxy.price}. Pay with USD, USDC, or $GRID.`,
};

/**
 * Customer pricing — folded from marketing/app/pricing/page.tsx into
 * web/'s design system during EPIC #422 Phase 3. The tiers are a
 * 4-column grid matching the apex landing's Pillars rhythm.
 */
const FEATURES: Record<string, string[]> = {
  [PRODUCTS.proxy.page]: [
    "Residential IPs across 195+ countries",
    "Per-byte category labels in audit log",
    "Session stickiness up to 30 minutes",
    "Geo-targeted at country and city level",
    "SOCKS5 + HTTP CONNECT",
  ],
};

const VOLUME = [
  { spend: "$0 - $500", discount: "List price", includes: "Standard support, audit log" },
  { spend: "$500 - $5,000", discount: "10% off", includes: "Priority email, custom geo-targeting" },
  { spend: "$5,000 - $50,000", discount: "20% off", includes: "Named contact, SLA, slack channel" },
  { spend: "$50,000+", discount: "Custom", includes: "Dedicated pool, custom contract" },
];

const FAQ: { q: string; a: React.ReactNode }[] = [
  {
    q: "How do I pay for a build?",
    a: `From a balance that you fill in advance, through Ping: 1 GRID costs ${GRID_PRICE}. ${TEST_NETWORK}`,
  },
  {
    q: "Do I need to KYC?",
    a: "Fiat payments through Stripe trigger Stripe's standard AML at high volume. On-chain USDC over $10K / month triggers Sumsub. $GRID-only customers face per-wallet limits.",
  },
  {
    q: "How does the $GRID 20% discount work?",
    a: "Pay invoices in $GRID rather than USDC, and the gateway applies a 20% discount.",
  },
];

export default function PricingPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Pricing"
        title="Pay per byte."
        subtitle={
          <>
            No annual contracts. No SDR calls. The list price applies from the
            first byte, with volume discounts on the way up. Pay with USD, USDC,
            or $GRID.
          </>
        }
      />

      <section id="tiers" className="border-b border-border">
        <div className="mx-auto max-w-6xl px-6 py-16">
          <div className="grid gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-2 lg:grid-cols-4">
            {ALL_PRODUCTS.map((p) => (
              <Card key={p.page} product={p} />
            ))}
          </div>
          <p className="mt-6 text-xs text-muted-foreground">
            {CLOSED} The proxy is priced in USD: USDC payments are list price,
            $GRID payments are 20% off. Stripe Tax handles your local VAT.
          </p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            Volume discounts
          </h2>
          <div className="mt-6 overflow-hidden rounded-lg border border-border">
            <table className="w-full text-left text-sm">
              <thead className="bg-muted">
                <tr>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Monthly spend
                  </th>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Discount
                  </th>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Includes
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border bg-background">
                {VOLUME.map((row) => (
                  <tr key={row.spend}>
                    <td className="px-4 py-3 text-foreground">{row.spend}</td>
                    <td className="px-4 py-3 text-foreground">{row.discount}</td>
                    <td className="px-4 py-3 text-muted-foreground">
                      {row.includes}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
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
                <dd className="mt-2 text-base leading-relaxed text-muted-foreground">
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

function Card({ product }: { product: Product }) {
  const onSale = product.state === "available";
  const planned = product.state === "planned";
  const features = FEATURES[product.page];
  return (
    <div className="flex flex-col gap-4 bg-background p-8">
      <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
        {product.name}
      </h2>
      <p className="text-2xl font-semibold tracking-tight text-foreground first-letter:uppercase">
        {planned ? product.state : product.price}
      </p>
      <p className="text-sm leading-relaxed text-muted-foreground">
        {onSale || planned ? null : `By invitation. `}
        {product.summary}
      </p>
      {features ? (
        <ul className="mt-2 space-y-2 text-sm text-muted-foreground">
          {features.map((f) => (
            <li key={f} className="flex items-start gap-2">
              <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-foreground/40" />
              <span>{f}</span>
            </li>
          ))}
        </ul>
      ) : null}
      <Link
        href={onSale ? "/customer" : product.page}
        className="mt-auto inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:border-foreground/40 hover:bg-muted"
      >
        {onSale ? "Get an API key" : planned ? `${product.name}: our plan` : "How it works"}
      </Link>
    </div>
  );
}
