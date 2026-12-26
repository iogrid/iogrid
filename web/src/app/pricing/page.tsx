import type { Metadata } from "next";
import Link from "next/link";
import {
  ALL_PRODUCTS,
  CLOSED,
  GRID_PRICE,
  KEEPING_PRICE,
  KEPT_DAYS,
  PHONE_EXAMPLES,
  PRODUCTS,
  TEST_NETWORK,
  type Product,
} from "@/content/products";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "Pricing — by the minute, by invitation",
  description: `A phone in the browser, by invitation: ${PRODUCTS.phones.price}. An iOS build, by invitation: ${PRODUCTS.iosBuild.price}. ${TEST_NETWORK}`,
};

/** What each kind of work costs. What is not open has no price here (content/products.ts). */
const FAQ: { q: string; a: React.ReactNode }[] = [
  {
    q: "How do I pay?",
    a: `From a balance that you fill in advance, through Ping: 1 GRID costs ${GRID_PRICE}. ${TEST_NETWORK}`,
  },
  {
    q: "Which minutes of a phone do I pay?",
    a: "Each started minute from the moment your phone is there until you press Pause, also when you close the page. Its start costs nothing.",
  },
  {
    q: "When does the day of a phone begin?",
    a: "With the first minute that you pay for it, and it lasts 24 hours. When you pause the phone and open it again on the same day, the first minutes go on where they stopped. Each phone has its own day.",
  },
  {
    q: "What does a phone in the browser (by invitation) cost in a day?",
    a: PHONE_EXAMPLES,
  },
  {
    q: "What does a paused phone cost?",
    a: `The minutes of a phone in the browser, by invitation, cost nothing while it is paused. What is saved in it costs ${KEEPING_PRICE}, open or paused. A phone in which nothing is saved costs nothing while it is paused.`,
  },
  {
    q: "What happens when my balance is empty?",
    a: `The phone is paused by itself. Nothing is deleted: the phone and what is saved in it stay for at least ${KEPT_DAYS} days, and you open it again when you have filled the balance.`,
  },
];

export default function PricingPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Pricing"
        title="Pay by the minute."
        subtitle={`${CLOSED} There is no monthly fee, and starting a phone costs nothing.`}
      />

      <Cards id="tiers" title="What you can use today" products={ALL_PRODUCTS.filter((p) => "price" in p)} />
      <Cards title="What comes later" products={ALL_PRODUCTS.filter((p) => !("price" in p))} />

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

function Cards({ id, title, products }: { id?: string; title: string; products: Product[] }) {
  return (
    <section id={id} className="border-b border-border">
      <div className="mx-auto max-w-5xl px-6 py-16">
        <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
          {title}
        </h2>
        <div
          className={`mt-8 grid gap-px overflow-hidden rounded-lg border border-border bg-border ${
            products.length === 3 ? "md:grid-cols-3" : "md:grid-cols-2"
          }`}
        >
          {products.map((p) => (
            <Card key={p.page} product={p} />
          ))}
        </div>
      </div>
    </section>
  );
}

function Card({ product }: { product: Product }) {
  const open = "price" in product;
  // The first price is the headline, and what else there is to say of it a line below.
  const [first, ...more] = open ? product.price.split("; ") : [product.state];
  return (
    <div className="flex flex-col gap-4 bg-background p-8">
      <h3 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
        {product.name}
      </h3>
      <p className="text-2xl font-semibold tracking-tight text-foreground first-letter:uppercase">
        {first}
      </p>
      {more.map((line) => (
        <p key={line} className="text-base font-medium text-foreground first-letter:uppercase">
          {line}.
        </p>
      ))}
      <p className="text-sm leading-relaxed text-muted-foreground">
        {open ? `By invitation. ` : null}
        {product.summary}
      </p>
      <Link
        href={product.page}
        className="mt-auto inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:border-foreground/40 hover:bg-muted"
      >
        {product.name}: {open ? "how it works" : "our plan"}
      </Link>
    </div>
  );
}
