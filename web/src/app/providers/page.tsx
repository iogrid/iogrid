import type { Metadata } from "next";
import Link from "next/link";
import { PRODUCTS } from "@/content/products";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "For providers — earn $GRID with an idle machine",
  description:
    "One command on a Mac, Linux or Windows machine. It shares bandwidth while nobody uses it and earns $GRID. Per-byte transparency.",
};

const STEPS = [
  {
    n: "1",
    title: "Run one command",
    body: "Sign in, copy the command, run it on the machine: macOS and Linux on Intel and ARM, Windows on x64. The program works only when nobody has used the machine for 5 minutes, and passes on at most 50 GB a month.",
  },
  {
    n: "2",
    title: "Earn $GRID",
    body: "Earnings are paid in $GRID tokens, with an optional 1.25× / 1.5× / 2× lockup multiplier. Cash, a free VPN and charity as other forms of pay-out are planned.",
  },
  {
    n: "3",
    title: "Watch every byte",
    body: "The dashboard shows live category labels for every byte that has transited your IP, broken down by customer and destination.",
  },
];

const PAYOUTS = [
  {
    tier: "Cash",
    detail: "Not available yet: a bank transfer of what your $GRID are worth.",
  },
  {
    tier: "Free VPN",
    detail: "Not available yet: an unlimited iogrid VPN in exchange for the bandwidth you share.",
  },
  {
    tier: "Charity",
    detail: "Not available yet: a donation of your earnings to a cause you pick.",
  },
  {
    tier: "$GRID",
    detail: "Native work-token on Solana. Lockup tier (30-day default, up to 1-year cliff for 2× multiplier) sets your earnings multiplier. See the token page for the full mechanics.",
  },
];

const HARDWARE = [
  {
    title: "Home Linux / Windows PC",
    body: "Sharing 30 GB / month of bandwidth: roughly $9 / month in $GRID. Docker and GPU work are planned.",
  },
  {
    title: "Apple Silicon Mac",
    body: "Sharing 30 GB + 4 idle Xcode hours per day: roughly $154 / month combined (bandwidth + iOS-build CI), in $GRID. 15× the economics of a bandwidth-only network.",
  },
  {
    title: "Homelab / always-on box",
    body: "An always-on Linux box shares bandwidth around the clock, up to the monthly limit you set. Docker and GPU work are planned.",
  },
];

const CONTROLS = [
  {
    title: "Limits on the machine",
    body: "Idle time, GB per month, processor and memory limits are in the program's config.toml on your machine, and the program checks them before it takes work.",
  },
  {
    title: "Every connection listed",
    body: "The transparency page lists what has passed through your machine, by category, customer and destination.",
  },
  {
    title: "Categories and blocks",
    body: "You can save the categories you accept and the destinations you refuse on the schedule page. Machines do not receive these choices yet.",
  },
];

const FAQ: { q: string; a: React.ReactNode }[] = [
  {
    q: "What hardware can be a provider?",
    a: "Desktops, laptops, and homelab boxes on macOS, Linux, or Windows (Windows on x64 only). Mobile devices (iOS / Android) are consume-only — they can use the VPN but they cannot earn. This is a platform policy designed around battery, thermals, and store-policy compliance.",
  },
  {
    q: "Will this slow my computer down?",
    a: "By default the daemon runs in idle-only mode (5-minute threshold), and it pauses while 30% of the processor or 25% of the memory is in use by any program. If you do notice an impact, tighten the limits in the program's config.toml.",
  },
  {
    q: "What about my electricity bill?",
    a: "Bandwidth-only providers see no measurable change. iOS builds draw real power on a Mac while they run.",
  },
  {
    q: "Can a customer see who I am?",
    a: "No. Customers see workload IDs, regions, and bandwidth bytes. Providers are pseudonymous from a customer's perspective. The audit log identifies the customer to the provider, not the other way around.",
  },
  {
    q: "What happens if my IP is used for something illegal?",
    a: "Anti-abuse runs at the coordinator before bytes reach your daemon — CSAM hashes, fraud blocklists, sanctions lists, customer category disallowances. If something slips through, the audit log gives you proof of what was attempted and from which customer. We handle takedown and law-enforcement liaison; we never disclose your identity without a court order.",
  },
];

export default function ProvidersPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Providers"
        title="Earn from idle hardware."
        subtitle="One command on a Mac, Linux or Windows machine. It shares bandwidth while nobody uses it and earns $GRID. Per-byte transparency."
      />

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16 md:py-20">
          <div className="flex flex-wrap gap-3">
            <Link
              href="/onboard"
              className="inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
            >
              Add a machine
            </Link>
            <Link
              href="/provider"
              className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
            >
              Open the dashboard
            </Link>
          </div>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What it is
          </h2>
          <p className="mt-6 text-base leading-relaxed text-muted-foreground">
            iogrid pays you for idle bandwidth or Xcode hours on hardware you
            already own. The program is a single binary, audited per byte. You
            see exactly what your IP is doing, and you can stop the program at
            any time.
          </p>
          <p className="mt-4 text-base leading-relaxed text-muted-foreground">
            Power asymmetry favours the supplier. Providers can kick customers
            off their hardware; customers cannot kick providers out of the
            network.
          </p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            How it works
          </h2>
          <div className="mt-8 grid gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-3">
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
        <div className="mx-auto max-w-4xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            Payout tiers
          </h2>
          <div className="mt-6 overflow-hidden rounded-lg border border-border">
            <table className="w-full text-left text-sm">
              <thead className="bg-muted">
                <tr>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Tier
                  </th>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    What you get
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border bg-background">
                {PAYOUTS.map((row) => (
                  <tr key={row.tier}>
                    <td className="px-4 py-3 text-foreground">{row.tier}</td>
                    <td className="px-4 py-3 text-muted-foreground">
                      {row.detail}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="mt-4 text-xs text-muted-foreground">
            Customers pay {PRODUCTS.proxy.price} for the residential proxy. See
            the{" "}
            <Link
              href="/pricing"
              className="text-foreground underline-offset-2 hover:underline"
            >
              pricing page
            </Link>{" "}
            for the full breakdown.
          </p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What your hardware earns
          </h2>
          <div className="mt-8 grid gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-3">
            {HARDWARE.map((h) => (
              <div key={h.title} className="flex flex-col gap-3 bg-background p-8">
                <h3 className="text-base font-semibold text-foreground">
                  {h.title}
                </h3>
                <p className="text-sm leading-relaxed text-muted-foreground">
                  {h.body}
                </p>
              </div>
            ))}
          </div>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What you control
          </h2>
          <div className="mt-8 grid gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-3">
            {CONTROLS.map((c) => (
              <div key={c.title} className="flex flex-col gap-3 bg-background p-8">
                <h3 className="text-base font-semibold text-foreground">
                  {c.title}
                </h3>
                <p className="text-sm leading-relaxed text-muted-foreground">
                  {c.body}
                </p>
              </div>
            ))}
          </div>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            Get started
          </h2>
          <p className="mt-6 text-base leading-relaxed text-muted-foreground">
            Sign in, copy one command, run it on the machine.
          </p>
          <div className="mt-6 flex flex-wrap gap-3">
            <Link
              href="/onboard"
              className="inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
            >
              Add a machine
            </Link>
            <Link
              href="/about"
              className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
            >
              Read our principles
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
