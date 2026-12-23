import type { Metadata } from "next";
import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title:
    "Pricing — residential proxy and iOS builds",
  description:
    "Customer pricing: $0.40/GB residential proxy, $0.04/minute iOS builds. USD, USDC, or $GRID.",
};

/**
 * Customer pricing — folded from marketing/app/pricing/page.tsx into
 * web/'s design system during EPIC #422 Phase 3. The marketing
 * PricingTable component was custom-built for marketing's tokens;
 * here we render the tiers inline as a 4-column grid matching the
 * apex landing's Pillars rhythm.
 */
interface PricingTier {
  id: string;
  name: string;
  /** Without a price the tier cannot be ordered yet. */
  price?: string;
  unit?: string;
  description: string;
  features?: string[];
  ctaHref: string;
  ctaLabel: string;
  highlight?: boolean;
}

const TIERS: PricingTier[] = [
  {
    id: "proxy",
    name: "Bandwidth proxy",
    price: "$0.40",
    unit: "per GB",
    description:
      "Residential IPs with cryptographic audit. 95% pool average; geo-targeting on every request.",
    features: [
      "Residential IPs across 195+ countries",
      "Per-byte category labels in audit log",
      "Session stickiness up to 30 minutes",
      "Geo-targeted at country and city level",
      "SOCKS5 + HTTP CONNECT",
      "Volume discounts above 500 GB / month",
    ],
    ctaHref: "/customer",
    ctaLabel: "Start with proxy",
  },
  {
    id: "ios-build",
    name: "iOS builds",
    price: "$0.04",
    unit: "per minute",
    description:
      "In preparation. Your Xcode project, built on a real Mac and paid by the minute.",
    features: [
      "Macs with Apple chips",
      "A virtual machine of its own for each build",
      "The finished app comes back to you",
      "No minimum spend",
    ],
    ctaHref: "/ios-build",
    ctaLabel: "Read more",
    highlight: true,
  },
  {
    id: "compute",
    name: "Containers",
    description: "Your containers on home PCs and Macs.",
    ctaHref: "/compute",
    ctaLabel: "What we plan",
  },
  {
    id: "gpu",
    name: "GPU jobs",
    description: "Your jobs on idle graphics cards and Apple chips.",
    ctaHref: "/gpu",
    ctaLabel: "What we plan",
  },
];

const VOLUME = [
  { spend: "$0 - $500", discount: "List price", includes: "Standard support, audit log" },
  { spend: "$500 - $5,000", discount: "10% off", includes: "Priority email, custom geo-targeting" },
  { spend: "$5,000 - $50,000", discount: "20% off", includes: "Named contact, SLA, slack channel" },
  { spend: "$50,000+", discount: "Custom", includes: "Dedicated pool, custom contract" },
];

const FAQ: { q: string; a: React.ReactNode }[] = [
  {
    q: "Is there a free tier?",
    a: "Every new account gets $5 in credit. No card required to start; we ask for one when you exceed it.",
  },
  {
    q: "Do I need to KYC?",
    a: "Fiat payments through Stripe trigger Stripe's standard AML at high volume. On-chain USDC over $10K / month triggers Sumsub. $GRID-only customers face per-wallet limits.",
  },
  {
    q: "What happens if a provider drops mid-job?",
    a: "Jobs are restartable; the gateway re-dispatches to another provider within seconds. You're only charged for completed seconds.",
  },
  {
    q: "How does the $GRID 20% discount work?",
    a: "Pay invoices in $GRID rather than USDC, and the gateway applies a 20% discount. The $GRID flows through to providers + the burn wallet.",
  },
];

export default function PricingPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Pricing"
        title="Pay per byte or minute."
        subtitle={
          <>
            No annual contracts. No SDR calls. The same per-unit price applies
            to a $5 spend and a $5,000 spend, with volume discounts kicking in
            on the way up. Pay with USD, USDC, or $GRID.
          </>
        }
      />

      <section id="tiers" className="border-b border-border">
        <div className="mx-auto max-w-6xl px-6 py-16">
          <div className="grid gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-2 lg:grid-cols-4">
            {TIERS.map((t) => (
              <TierCard key={t.id} tier={t} />
            ))}
          </div>
          <p className="mt-6 text-xs text-muted-foreground">
            All prices in USD. USDC payments are list price. $GRID payments
            are 20% off. Stripe Tax handles your local VAT.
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

function TierCard({ tier }: { tier: PricingTier }) {
  return (
    <div
      className={`flex flex-col gap-4 bg-background p-8 ${tier.highlight ? "ring-1 ring-inset ring-primary" : ""}`}
    >
      <div className="flex items-center justify-between">
        <span className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
          {tier.name}
        </span>
        {tier.highlight ? (
          <span className="rounded-full bg-primary px-2 py-0.5 text-xs font-medium text-primary-foreground">
            Differentiator
          </span>
        ) : null}
      </div>
      <div className="flex items-baseline gap-2">
        <span className="text-3xl font-semibold tracking-tight text-foreground">
          {tier.price ?? "Not yet"}
        </span>
        <span className="text-sm text-muted-foreground">{tier.unit}</span>
      </div>
      <p className="text-sm leading-relaxed text-muted-foreground">
        {tier.description}
      </p>
      <ul className="mt-2 space-y-2 text-sm text-muted-foreground">
        {tier.features?.map((f) => (
          <li key={f} className="flex items-start gap-2">
            <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-foreground/40" />
            <span>{f}</span>
          </li>
        ))}
      </ul>
      <Link
        href={tier.ctaHref}
        className="mt-auto inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:border-foreground/40 hover:bg-muted"
      >
        {tier.ctaLabel}
      </Link>
    </div>
  );
}
