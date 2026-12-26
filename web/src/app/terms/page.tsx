import type { Metadata } from "next";
import { OWNERS_ARE_PAID, PRODUCTS } from "@/content/products";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "Terms of Service",
  description:
    "Terms for owners of machines, terms for customers, and the Acceptable Use Policy of ioGrid.",
};

// /terms (Closes #463): the one page with the terms. /legal/tos and /legal/aup lead here.

const LAST_UPDATED = "2026-12-26";

const PROVIDER_TOS = [
  {
    h: "P1. Eligibility",
    body: "You can pair the iogrid daemon if you are 18+, legally responsible for the network connection you're sharing, and not located in an OFAC-sanctioned jurisdiction. You can run the daemon on hardware you own or have explicit permission to use.",
  },
  {
    h: "P2. What you're providing",
    body: "Bandwidth, measured in bytes. There is no cap yet: a machine passes on customer traffic as long as the iogrid program on it runs, and you can stop the program at any time. Idle computing time as well: CPU and GPU cycles for containers, which are planned, and iOS builds on a Mac, by invitation and only with your yes. Such a build, or a phone that a customer uses in the browser, runs in a virtual machine of its own, which is deleted afterwards. Private apps and phones come only to a Mac that ioGrid has checked. These terms apply to such work from its first job on, trials included. We never bill you.",
  },
  {
    h: "P3. Your share",
    body: `${OWNERS_ARE_PAID} It is sent to the Solana wallet that you connect on your earnings page. Builds of your own earn nothing. Shared bandwidth is recorded in your account and not paid yet. Cash, a free VPN and a donation to a charity are planned.`,
  },
  {
    h: "P4. Abuse",
    body: "What passes through your machine is listed at /provider/audit. You cannot block a single destination, category, customer or country yet; to refuse them, stop the program. The program lets customers reach the public internet only, never your machine or your home network. Customers answer for what they send, not you.",
  },
  {
    h: "P5. Termination",
    body: "Either side can end this at any time. What is recorded for you stays recorded when you leave. We can shut out a machine that breaks these terms.",
  },
];

const CUSTOMER_TOS = [
  {
    h: "C1. Acceptable use",
    body: "Use ioGrid for lawful work with apps and data that are yours or that you may use. The Acceptable Use Policy below says what is forbidden. We answer lawful requests of the authorities.",
  },
  {
    h: "C2. Billing",
    body: `By invitation, a phone in the browser and an iOS build each cost ${PRODUCTS.phones.price}. We take it from a balance that you fill in advance, through Ping. The $GRID is on a test network and has no value.`,
  },
  {
    h: "C3. Availability",
    body: "ioGrid is new and open by invitation only. We do not promise that it is always available.",
  },
  {
    h: "C4. Data",
    body: "Your source, your apps and your results stay yours. We use them for your builds and phones only. We keep the files of a build for 3 days after its end, and the app of a phone as long as the phone, and 7 days after you delete it.",
  },
  {
    h: "C5. Termination",
    body: "You can stop at any time and ask us to delete your account (/account/danger-zone). /privacy says what we keep, and for how long.",
  },
];

const AUP = [
  {
    h: "A1. Forbidden",
    body: "Pictures of child abuse, malware, phishing, fraud, stolen accounts, attacks on others or on their services, stalking of a person, and anything for countries or persons under sanctions.",
  },
  {
    h: "A2. Only with a permission",
    body: "Load on a service of somebody else, tests of its protection, and the collection of personal data from it. All three only with a written permission of whoever runs that service.",
  },
  {
    h: "A3. Enforcement",
    body: "We stop work that breaks these rules and tell you why. We can take back an API key and close an account.",
  },
];

export default function TermsPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Legal"
        title="Terms of Service + Acceptable Use Policy"
        subtitle={`For owners of machines, for customers, and what nobody may do. Last updated ${LAST_UPDATED}.`}
      />
      <section id="owners" className="scroll-mt-20 border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            Terms for owners of machines
          </h2>
          <dl className="mt-8 space-y-8">
            {PROVIDER_TOS.map((row) => (
              <div key={row.h}>
                <dt className="text-base font-semibold text-foreground">
                  {row.h}
                </dt>
                <dd className="mt-2 text-sm leading-relaxed text-muted-foreground">
                  {row.body}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      </section>
      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            Customer Terms of Service
          </h2>
          <dl className="mt-8 space-y-8">
            {CUSTOMER_TOS.map((row) => (
              <div key={row.h}>
                <dt className="text-base font-semibold text-foreground">
                  {row.h}
                </dt>
                <dd className="mt-2 text-sm leading-relaxed text-muted-foreground">
                  {row.body}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      </section>
      <section id="use" className="scroll-mt-20 border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            Acceptable Use Policy
          </h2>
          <dl className="mt-8 space-y-8">
            {AUP.map((row) => (
              <div key={row.h}>
                <dt className="text-base font-semibold text-foreground">
                  {row.h}
                </dt>
                <dd className="mt-2 text-sm leading-relaxed text-muted-foreground">
                  {row.body}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      </section>
    </MarketingShell>
  );
}
