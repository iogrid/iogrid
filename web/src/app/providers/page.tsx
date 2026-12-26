import type { Metadata } from "next";
import Link from "next/link";
import { BEFORE } from "@/content/before-switches";
import {
  ASK_FOR_INVITATION,
  CLOSED,
  CONNECTION_OF_A_MAC,
  MAC_NEEDS_WORDS,
  OWNER_MINUTE,
  OWNER_PHONE,
  OWNER_SHARE,
  OWNERS_ARE_PAID,
  PRODUCTS,
} from "@/content/products";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";
import { programHasSwitches } from "@/lib/hosts";

export const metadata: Metadata = {
  title: "For providers — your Mac works for customers, by invitation",
  description: `One command on your Mac, by invitation. ${OWNERS_ARE_PAID} Per-byte transparency.`,
};

// `switches`: see programHasSwitches().
const steps = (switches: boolean) => [
  {
    n: "1",
    title: "Run one command",
    body: switches
      ? `${CLOSED} Copy the command and run it on the machine: macOS and Linux on Intel and ARM, Windows on x64. ${CONNECTION_OF_A_MAC}`
      : BEFORE.command,
  },
  {
    n: "2",
    title: "Your Mac earns",
    body: `Only with your yes, a Mac builds iOS apps, by invitation, and runs them on phones in the customer's browser. First it prepares itself for an hour or more, and private apps come only after ioGrid has checked it. ${switches ? "Work of your own earns nothing." : BEFORE.notPaid}`,
  },
  {
    n: "3",
    title: "Watch every byte",
    body: "The dashboard shows live category labels for every byte that has transited your IP, broken down by customer and destination.",
  },
];

const PAYOUTS = [
  {
    tier: "$GRID",
    detail: `${OWNER_MINUTE} for each minute of an iOS build, by invitation. A phone in the browser, by invitation, brings ${OWNER_PHONE}. That is ${OWNER_SHARE} of what the customer pays for the minutes. It is sent to your Solana wallet, on a test network and without value.`,
  },
  {
    tier: "Cash",
    detail: "Planned: a bank transfer.",
  },
  {
    tier: "Free VPN",
    detail: "Planned: an unlimited iogrid VPN in exchange for the bandwidth you share.",
  },
  {
    tier: "Charity",
    detail: "Planned: a donation to a cause you pick.",
  },
];

const hardware = (switches: boolean) => [
  {
    title: "Mac with an Apple chip",
    body: switches
      ? `With your yes it builds apps and runs phones for customers, by invitation. It needs ${MAC_NEEDS_WORDS}`
      : BEFORE.mac,
  },
  {
    title: "Home Linux / Windows PC",
    body: switches ? "Earns nothing today. Docker and GPU work are planned." : BEFORE.pc,
  },
  {
    title: "Homelab / always-on box",
    body: switches
      ? "Earns nothing today, also when it is always on. Docker and GPU work are planned."
      : BEFORE.alwaysOn,
  },
];

const controls = (switches: boolean) => [
  {
    title: "On or off",
    body: switches
      ? "Customers use your machine only for what you have switched on, and you can stop the program at any time. Limits on hours, amount or use of the processor are not applied yet."
      : BEFORE.onOrOff,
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

const faq = (switches: boolean): { q: string; a: React.ReactNode }[] => [
  {
    q: "What hardware can be a provider?",
    a: "Desktops, laptops, and homelab boxes on macOS, Linux, or Windows (Windows on x64 only). Mobile devices (iOS / Android) are consume-only — they can use the VPN but they cannot earn. This is a platform policy designed around battery, thermals, and store-policy compliance.",
  },
  {
    q: "Will this slow my computer down?",
    a: `${
      switches
        ? "It can, when you have switched on builds and phones: while one runs, also while you use the Mac, it takes most of the processors and a part of your internet connection."
        : BEFORE.slower
    } If you notice it, stop the program: iogridd stop on macOS and Linux, sc.exe stop iogridd in PowerShell as administrator on Windows. It starts again with the machine; iogridd uninstall removes it.`,
  },
  {
    q: "What about my electricity bill?",
    a: "Sharing bandwidth makes no measurable change.",
  },
  {
    q: "Can a customer see who I am?",
    a: "No. Customers see workload IDs, regions, and bandwidth bytes. Providers are pseudonymous from a customer's perspective. The audit log identifies the customer to the provider, not the other way around.",
  },
  {
    q: "What happens if my IP is used for something illegal?",
    a: "The program lets customers reach the public internet only, never your machine or your home network, and no mail servers. If somebody asks you about a connection, the list on your transparency page shows when it was, where it went and for which customer. Write to us and we help you with it.",
  },
];

export default function ProvidersPage() {
  const switches = programHasSwitches();
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Providers, by invitation"
        title="Your Mac works for customers, and you earn."
        subtitle={OWNERS_ARE_PAID}
      />

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16 md:py-20">
          <div className="flex flex-wrap gap-3">
            <Link
              href="/onboard"
              className="inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
            >
              I have an invitation: add a machine
            </Link>
            <a
              href={ASK_FOR_INVITATION}
              className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
            >
              Ask for an invitation
            </a>
          </div>
          <p className="mt-4 text-sm text-muted-foreground">
            No invitation yet? Tell us which Mac you have and how much memory it
            has. Without an invitation you cannot add a machine.
          </p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What it is
          </h2>
          <p className="mt-6 text-base leading-relaxed text-muted-foreground">
            Customers use hardware that you already own, and iogrid records your
            share of each job. The program is a single file. You see what passes
            through your connection, and you can stop the program at any time.
          </p>
          <p className="mt-4 text-base leading-relaxed text-muted-foreground">
            Power asymmetry favours the supplier. Providers can leave at any
            moment; customers cannot kick providers out of the network.
          </p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            How it works
          </h2>
          <div className="mt-8 grid gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-3">
            {steps(switches).map((s) => (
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
            What you earn
          </h2>
          <div className="mt-6 overflow-hidden rounded-lg border border-border">
            <table className="w-full text-left text-sm">
              <thead className="bg-muted">
                <tr>
                  <th className="px-4 py-3 text-xs font-medium uppercase tracking-wider text-muted-foreground">
                    Way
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
            By invitation, customers pay {PRODUCTS.iosBuild.price} for an iOS
            build. A phone in the browser, by invitation, costs them{" "}
            {PRODUCTS.phones.price}. See the{" "}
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
            What your hardware can do
          </h2>
          <div className="mt-8 grid gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-3">
            {hardware(switches).map((h) => (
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
            {controls(switches).map((c) => (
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
            With an invitation: sign in, copy one command, run it on the machine.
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
            {faq(switches).map((row) => (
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
