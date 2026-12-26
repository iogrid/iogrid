import Link from "next/link";
import {
  ALL_PRODUCTS,
  ASK_FOR_INVITATION,
  CLOSED,
  OWNERS_ARE_PAID,
  PRODUCTS,
  TEST_NETWORK,
  label,
} from "@/content/products";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { MyAccount } from "@/components/marketing/my-account";
import { Hero } from "@/components/marketing-rich/Hero";
import { FeatureGrid, type Feature } from "@/components/marketing-rich/FeatureGrid";
import { TransparencyDemoEmbed } from "@/components/marketing-rich/TransparencyDemoEmbed";
import { ComparisonTable } from "@/components/marketing-rich/ComparisonTable";
import { auth } from "@/lib/auth";
import { hasSession } from "@/lib/has-session";

const STEPS = [
  "Choose your app from your device.",
  "Open the phone. It runs on a real Mac, and you use it in your browser.",
  "Pause it when you are done. It stays until you delete it.",
];

/** The kinds of work as cards, with the price of what can be used. */
const cards = (open: boolean): Feature[] =>
  ALL_PRODUCTS.filter((p) => "price" in p === open).map((p) => ({
    title: label(p),
    body: "price" in p ? `${p.summary} ${p.price}.` : p.summary,
  }));

export default async function LandingPage() {
  const user = (await hasSession()) ? (await auth())?.user : undefined;
  const name = user?.name || user?.email;
  return (
    <MarketingShell>
      {name && <MyAccount name={name} />}
      <Hero
        eyebrow="By invitation"
        title={
          <>
            Your app on a phone,{" "}
            <span className="text-primary-500">in your browser</span>.
          </>
        }
        subtitle={
          <>
            Use your Android app, or your iPhone app made for the simulator, on
            any computer. ioGrid builds iPhone apps on real Macs too.{" "}
            {OWNERS_ARE_PAID}
          </>
        }
        primaryCta={{ href: PRODUCTS.phones.page, label: "See how it works" }}
        secondaryCta={{ href: "/providers", label: "Become a provider, by invitation" }}
        rightSlot={
          <ol className="card space-y-5">
            {STEPS.map((step, i) => (
              <li key={step} className="flex items-start gap-4 text-neutral-700">
                <span className="font-tabular text-2xl font-bold text-primary-500">
                  {i + 1}
                </span>
                <span className="pt-1">{step}</span>
              </li>
            ))}
          </ol>
        }
      />

      <FeatureGrid
        title="What you can use today."
        subtitle={`Both by invitation. You pay by the minute, from a balance that you fill in advance. ${TEST_NETWORK}`}
        features={cards(true)}
        columns={2}
      />

      <FeatureGrid title="What comes later." features={cards(false)} columns={3} />

      <section className="container-page py-16">
        <div className="rounded-2xl border border-neutral-200 bg-neutral-50 p-8 text-center md:p-12">
          <h2 className="h-section text-neutral-900">You have an app?</h2>
          <p className="mx-auto mt-4 max-w-2xl text-lead">
            {CLOSED} Tell us what your app does and whether it is for Android or
            for the iPhone.
          </p>
          <div className="mt-8 flex flex-wrap justify-center gap-3">
            <a href={ASK_FOR_INVITATION} className="btn-primary">
              Ask for an invitation
            </a>
            <Link href="/pricing" className="btn-secondary">
              See pricing
            </Link>
          </div>
        </div>
      </section>

      <section className="container-page py-16">
        <div className="rounded-2xl bg-primary-900 px-8 py-16 text-white">
          <div className="grid items-center gap-12 lg:grid-cols-2">
            <div>
              <span className="pill bg-primary-700/50 text-primary-100">
                For owners of machines
              </span>
              <h2 className="h-section mt-4 text-white">
                The mesh that shows you every byte.
              </h2>
              <p className="mt-4 text-lg text-primary-100">
                What passes through your machine is listed in your dashboard:
                the category, the customer and the destination. You can stop at
                any time; blocking a single category, customer or destination is
                planned.
              </p>
              <p className="mt-4 text-sm text-primary-200">
                We exist because Hola sold its users&rsquo; bandwidth without
                meaningful consent in 2015. The whole industry inherited that
                opacity. We&rsquo;re building the opposite.
              </p>
              <Link
                href="/providers"
                className="btn-primary mt-8 bg-white text-primary-700 hover:bg-neutral-50"
              >
                See what a provider does
              </Link>
            </div>
            <div className="lg:justify-self-end">
              <TransparencyDemoEmbed />
            </div>
          </div>
        </div>
      </section>

      <section className="container-page py-16">
        <div className="mx-auto max-w-3xl text-center">
          <h2 className="h-section text-neutral-900">
            Add a machine with one command.
          </h2>
          <p className="mt-4 text-lead">
            {CLOSED} Then copy the command and run it on your Mac, Linux or
            Windows machine. The page shows the machine as soon as it is online.
          </p>
          <div className="mt-8 flex flex-wrap justify-center gap-3">
            <Link href="/onboard" className="btn-primary">
              Add a machine
            </Link>
            <Link href="/install" className="btn-secondary">
              How it works
            </Link>
          </div>
        </div>
      </section>

      <ComparisonTable />
    </MarketingShell>
  );
}
