import type { Metadata } from "next";
import { ownerTerms, ownerTermsVersion } from "@/content/owner-terms";
import { homesArePlaces, programHasSwitches } from "@/lib/hosts";
import { KEEPING_PRICE, KEPT_DAYS, PRODUCTS, VPN, VPN_PRICE } from "@/content/products";
import { WHO_SEES_WHAT } from "@/lib/vpn";
import { Outside } from "@/outside/frame";
import { Head } from "@/design";

export const metadata: Metadata = {
  title: "Terms of Service",
  description:
    "Terms for owners of machines, terms for customers, and the Acceptable Use Policy of ioGrid.",
};

// /terms (Closes #463): the one page with the terms. /legal/tos and /legal/aup lead here.

/** The texts below; the one for owners has its own date. */
const LAST_UPDATED = "2027-01-02";

/** What the signs of others ask for (design/os.tsx, web/THIRD_PARTY.md). The sentence about the robot is Google's own. */
const SIGNS = [
  "Tux, the penguin that stands for Linux, was drawn by Larry Ewing with The GIMP, and drawn again as lines by Simon Budig and Garrett LeSage.",
  "The notice that goes with it: These drawings are copyrighted by Larry Ewing and Simon Budig (penguin-variant.sk also by Anja Gerwinski), redistribution is free but has to include this README/Copyright notice.",
  "The Android robot is reproduced or modified from work created and shared by Google and used according to terms described in the Creative Commons 3.0 Attribution License.",
  "Windows and its logo are trademarks of Microsoft. Apple, its logo, Mac and iPhone are trademarks of Apple. Android is a trademark of Google. Linux is the registered trademark of Linus Torvalds.",
  "We show these signs only to say which kind of computer or phone is meant. None of these companies and people has made, checked or recommended ioGrid.",
];

const CUSTOMER_TOS = [
  {
    h: "C1. Acceptable use",
    body: "Use ioGrid for lawful work with apps and data that are yours or that you may use. The Acceptable Use Policy below says what is forbidden. We answer lawful requests of the authorities.",
  },
  {
    h: "C2. Billing",
    body: `A phone in the browser, by invitation, costs ${PRODUCTS.phones.price}. A day is the 24 hours from the first minute that you pay for this phone. What is saved in a phone costs ${KEEPING_PRICE}, open or paused. An iOS build, by invitation, costs ${PRODUCTS.iosBuild.price}. We take all of it from a balance that you fill in advance, through Ping. With an empty balance the phone is paused, and what is saved in it stays for at least ${KEPT_DAYS} days. The $GRID is on a test network and has no value.`,
  },
  {
    h: "C3. Availability",
    body: "ioGrid is new, and most of it is open by invitation only. We do not promise that it is always available.",
  },
  {
    h: "C4. Data",
    body: "Your source, your apps and your results stay yours. We use them for your builds and phones only. How long we keep them stands at /privacy.",
  },
  {
    h: "C5. Termination",
    body: "You can stop at any time and ask us to delete your account: write to support@iogrid.org. /privacy says what we keep, and for how long.",
  },
  {
    h: "C6. The VPN",
    body: (
      <>
        The VPN leads what your device sends and receives through a computer of ioGrid, so that websites meet you at the place that you
        choose. You pay from your balance: {VPN_PRICE}. Who signs in gets {VPN.start} GRID once. When your balance is empty the VPN
        ends, and you owe nothing. Where the VPN asks for no account, as in its older versions, it has {VPN.freeGB} GB a month. A month that you paid before
        runs to its end. We do not have its code and cannot give it to you again: keep it. The computer that you go out through sees which servers you reach and from which address you come:{" "}
        <a href={`${VPN.page}#${WHO_SEES_WHAT}`}>who sees what</a>. The Acceptable Use Policy below holds for the VPN too.
      </>
    ),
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
  const is = [programHasSwitches(), homesArePlaces()] as const;
  const version = ownerTermsVersion(...is);
  const lastUpdated = [LAST_UPDATED, version].sort().at(-1);
  return (
    <Outside>
      <Head
        title="Terms of Service + Acceptable Use Policy"
        lead={`For owners of machines, for customers, and what nobody may do. Last updated ${lastUpdated}.`}
      />
      <section id="owners" className="scroll-mt-20 border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            Terms for owners of machines
          </h2>
          <p className="mt-2 text-sm text-muted-foreground">Version of {version}</p>
          <dl className="mt-8 space-y-8">
            {ownerTerms(...is).map((row) => (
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
      <section id="signs" className="scroll-mt-20 border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            The signs of others
          </h2>
          {SIGNS.map((line) => (
            <p key={line} className="mt-4 text-sm leading-relaxed text-muted-foreground">
              {line}
            </p>
          ))}
        </div>
      </section>
    </Outside>
  );
}
