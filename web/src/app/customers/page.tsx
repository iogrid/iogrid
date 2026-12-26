import type { Metadata } from "next";
import Link from "next/link";
import {
  ALL_PRODUCTS,
  ASK_FOR_INVITATION,
  GRID_PRICE,
  KEEPING_PRICE,
  MY_PHONES,
  PRODUCTS,
  TEST_NETWORK,
  label,
  type Product,
} from "@/content/products";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "For customers — your app on a phone in the browser, by invitation",
  description: `By invitation, for ${PRODUCTS.phones.price}: your app on a phone in your browser. ${TEST_NETWORK}`,
};

// /customers: what somebody who does not share a machine can use (Refs #460), and the
// page of the phones in the browser. What is open, and what is not, comes from
// content/products.ts.

const PHONE = [
  {
    title: "Choose your app",
    body: "An Android app (.apk), or an iPhone app made for the simulator (.zip). Take it from your device or from a build that ioGrid has made. iPhones are open for some workspaces only, and the page says whether yours is one of them.",
  },
  {
    title: "Open the phone",
    body: "It runs in your browser, on a computer or on a mobile. You touch it, type on it and turn it like one in your hand.",
  },
  {
    title: "Keep it",
    body: "The phone stays until you delete it. While it is paused, only what is saved in it costs something. Its card says whether what you do in it is saved.",
  },
];

const FAQ = [
  {
    q: "What does it cost?",
    a: `A phone in the browser, by invitation: ${PRODUCTS.phones.price}. What is saved in it costs ${KEEPING_PRICE}, open or paused. An iOS build, by invitation: ${PRODUCTS.iosBuild.price}. We take it from a balance that you fill in advance: 1 GRID costs ${GRID_PRICE}. With nothing left, the phone is paused by itself. ${TEST_NETWORK}`,
  },
  {
    q: "Can I use the app that I have for my real iPhone?",
    a: "No, an .ipa does not run there. The app has to be made for the simulator. An iOS build, by invitation, can make it for you.",
  },
  {
    q: "Where does the phone run?",
    a: "On a Mac with an Apple chip, in a virtual machine of its own. That machine is deleted when you pause the phone.",
  },
];

export default function CustomersPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="For customers, by invitation"
        title="Your app on a phone in your browser."
        subtitle="Choose your app and use it at once, without a phone in your hand. ioGrid builds iPhone apps too."
      />

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <div className="flex flex-wrap gap-3">
            <Link
              href={MY_PHONES}
              className="inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
            >
              I have an invitation: open My phones
            </Link>
            <a
              href={ASK_FOR_INVITATION}
              className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
            >
              Ask for an invitation
            </a>
          </div>
          <p className="mt-4 text-sm text-muted-foreground">
            No invitation yet? Tell us what your app does and whether it is for
            Android or for the iPhone.
          </p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What you can use today
          </h2>
          <ProductList products={ALL_PRODUCTS.filter((p) => "price" in p)} />
          <p className="mt-6 text-sm text-muted-foreground">{TEST_NETWORK}</p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            How a phone works
          </h2>
          <Texts rows={PHONE} />
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-5xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What comes later
          </h2>
          <ProductList products={ALL_PRODUCTS.filter((p) => !("price" in p))} />
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            FAQ
          </h2>
          <Texts rows={FAQ.map(({ q, a }) => ({ title: q, body: a }))} />
        </div>
      </section>
    </MarketingShell>
  );
}

function Texts({ rows }: { rows: { title: string; body: string }[] }) {
  return (
    <dl className="mt-8 space-y-6">
      {rows.map((r) => (
        <div key={r.title}>
          <dt className="text-base font-semibold text-foreground">{r.title}</dt>
          <dd className="mt-2 text-sm leading-relaxed text-muted-foreground">
            {r.body}
          </dd>
        </div>
      ))}
    </dl>
  );
}

function ProductList({ products }: { products: Product[] }) {
  return (
    <div className="mt-8 grid gap-8 md:grid-cols-3">
      {products.map((p) => (
        <div key={p.page} className="space-y-3">
          <h3 className="text-base font-semibold text-foreground">
            {p === PRODUCTS.phones ? (
              label(p)
            ) : (
              <Link href={p.page} className="underline-offset-2 hover:underline">
                {label(p)}
              </Link>
            )}
          </h3>
          <p className="text-sm leading-relaxed text-muted-foreground">
            {p.summary}
            {"price" in p ? ` ${p.price}.` : null}
          </p>
        </div>
      ))}
    </div>
  );
}
