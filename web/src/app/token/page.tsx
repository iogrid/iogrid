import type { Metadata } from "next";
import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "$GRID — what it is today and what we plan",
  description:
    "$GRID runs on a Solana test network today: it has no value, and paying out is not open yet. This page says what is planned.",
};

const STEPS = [
  {
    n: "1",
    title: "Customers pay in USD, USDC, or $GRID",
    body: "Stripe USD and on-chain USDC settle at list price. $GRID gets a 20% discount.",
  },
  {
    n: "2",
    title: "98% to providers, 2% buyback-burn",
    body: "Of every dollar of revenue, 2% is to be converted to $GRID and burned. The remaining 98% is to go to providers in proportion to their contribution.",
  },
];

const PARAMS = [
  { col: "Symbol", value: "$GRID" },
  { col: "Network", value: "Solana (SPL Token-2022)" },
  { col: "Initial supply", value: "1,000,000,000 (1 billion)" },
  { col: "Decimals", value: "9 (Solana standard)" },
  { col: "Emission curve", value: "Halving every 2 years" },
  { col: "Year-1 emission", value: "50M $GRID (5% of supply)" },
  { col: "Burn-rate target", value: "≥2% of monthly revenue → buyback → burn" },
  { col: "Treasury custody", value: "3-of-5 Squads Protocol multisig" },
  { col: "Liquidity venue", value: "Raydium CLMM $GRID/USDC, LP locked 4 years" },
];

const ALLOCATION = [
  { slice: "Provider rewards pool", pct: "50%", supply: "500M", terms: "Vested linear over 10 years (halving baked in)" },
  { slice: "Team", pct: "15%", supply: "150M", terms: "4-year vest, 1-year cliff" },
  { slice: "Treasury / Governance", pct: "10%", supply: "100M", terms: "Multisig-controlled" },
  { slice: "Strategic investors", pct: "10%", supply: "100M", terms: "12-month cliff, 24-month linear vest" },
  { slice: "Community / ecosystem", pct: "10%", supply: "100M", terms: "Airdrops, bounties, grants, validator rewards" },
  { slice: "Initial DEX liquidity", pct: "5%", supply: "50M", terms: "Paired with USDC on Raydium at TGE" },
];

const EMISSION = [
  { years: "0 – 2", rate: "50M / year" },
  { years: "2 – 4", rate: "25M / year" },
  { years: "4 – 6", rate: "12.5M / year" },
  { years: "6 – 8", rate: "6.25M / year" },
  { years: "8 – 10", rate: "3.125M / year" },
  { years: "10+", rate: "0 — only burns remove supply" },
];

const USE_CASES = [
  {
    title: "Provider work-token",
    body: "Providers get $GRID for the bandwidth they share.",
  },
  {
    title: "Customer pay-with-discount",
    body: "Customers who pay in $GRID get a 20% discount.",
  },
];

const FAQ: { q: string; a: React.ReactNode }[] = [
  {
    q: "Can I get my $GRID paid out?",
    a: "Not yet. Your share of each job is recorded and shown in your account, in $GRID on a test network, without value. Paying out is not open yet.",
  },
  {
    q: "Where can I trade $GRID?",
    a: "Nowhere yet. The planned venue is a Raydium pool ($GRID/USDC) on Solana. The planned lock of the liquidity is 4 years.",
  },
  {
    q: "Is $GRID a security?",
    a: "iogrid Foundation operates from the Cayman Islands and will geo-block US persons at launch. Strategic investor allocations are planned under Reg D / Reg S. None of that is legal advice — consult your own counsel.",
  },
  {
    q: "What happens to revenue from customers paying in fiat?",
    a: "Today it is recorded, with the provider's share of it. Burning 2% and paying out the rest are planned.",
  },
];

export default function TokenPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Token"
        title="$GRID: on a test network, without value."
        subtitle="iogrid counts in $GRID: a provider's share of each job is recorded in it. Paying out is not open yet, and $GRID cannot be bought or sold. Below is what we plan."
      />

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16 md:py-20">
          <div className="flex flex-wrap gap-3">
            <Link
              href="/burn"
              className="inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
            >
              Live burn dashboard
            </Link>
            <Link
              href="/transparency"
              className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
            >
              Read the transparency report
            </Link>
          </div>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What we plan
          </h2>
          <p className="mt-6 text-base leading-relaxed text-muted-foreground">
            A Solana token with a fixed supply of 1 billion, an emission that
            halves every 2 years, and 2% of revenue used to buy and burn it.
            Providers get it for their bandwidth; customers who pay in it get a
            20% discount. None of the numbers below is final.
          </p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            How it is planned to work
          </h2>
          <div className="mt-8 grid gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-2">
            {STEPS.map((s) => (
              <div key={s.n} className="flex flex-col gap-3 bg-background p-8">
                <span className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
                  Step {s.n}
                </span>
                <h3 className="text-base font-semibold text-foreground">
                  {s.title}
                </h3>
                <p className="text-sm leading-relaxed text-muted-foreground">
                  {s.body}
                </p>
              </div>
            ))}
          </div>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            Planned parameters
          </h2>
          <div className="mt-6 overflow-hidden rounded-lg border border-border">
            <table className="w-full text-left text-sm">
              <tbody className="divide-y divide-border bg-background">
                {PARAMS.map((row) => (
                  <tr key={row.col}>
                    <td className="px-4 py-3 text-muted-foreground">
                      {row.col}
                    </td>
                    <td className="px-4 py-3 text-foreground">{row.value}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-4xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            Planned allocation
          </h2>
          <div className="mt-6 overflow-hidden rounded-lg border border-border">
            <table className="w-full text-left text-sm">
              <thead className="bg-muted">
                <tr>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Slice
                  </th>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    %
                  </th>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Supply
                  </th>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Terms
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border bg-background">
                {ALLOCATION.map((row) => (
                  <tr key={row.slice}>
                    <td className="px-4 py-3 text-foreground">{row.slice}</td>
                    <td className="px-4 py-3 text-foreground">{row.pct}</td>
                    <td className="px-4 py-3 text-foreground">{row.supply}</td>
                    <td className="px-4 py-3 text-muted-foreground">
                      {row.terms}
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
            Planned emission
          </h2>
          <div className="mt-6 overflow-hidden rounded-lg border border-border">
            <table className="w-full text-left text-sm">
              <thead className="bg-muted">
                <tr>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Years from TGE
                  </th>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Provider emission rate
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border bg-background">
                {EMISSION.map((row) => (
                  <tr key={row.years}>
                    <td className="px-4 py-3 text-foreground">{row.years}</td>
                    <td className="px-4 py-3 text-foreground">{row.rate}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="mt-4 text-xs text-muted-foreground">
            To be fixed in the token program before the launch.
          </p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What it is planned for
          </h2>
          <div className="mt-8 grid gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-2">
            {USE_CASES.map((u) => (
              <div key={u.title} className="flex flex-col gap-3 bg-background p-8">
                <h3 className="text-base font-semibold text-foreground">
                  {u.title}
                </h3>
                <p className="text-sm leading-relaxed text-muted-foreground">
                  {u.body}
                </p>
              </div>
            ))}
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
