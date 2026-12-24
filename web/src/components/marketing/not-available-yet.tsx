import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";
import { PRODUCTS, label, type Product } from "@/content/products";

/**
 * Page of a kind of work that customers cannot order yet: what is planned, what
 * is missing, what works today. No code sample and no order button, so that
 * nobody signs up for something that refuses every job (Refs #861, #864).
 */
export function NotAvailableYet({
  product,
  title,
  plan,
  missing,
  children,
}: {
  product: Exclude<Product, { state: "available" }>;
  title: string;
  plan: string;
  missing: string[];
  children?: React.ReactNode;
}) {
  return (
    <MarketingShell>
      <PageHero
        eyebrow={label(product)}
        title={title}
        subtitle="Not available yet. You cannot order it today."
      />

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What we plan
          </h2>
          <p className="mt-6 text-base leading-relaxed text-muted-foreground">
            {plan}
            {product.state === "in preparation"
              ? ` The planned price is ${product.plannedPrice}.`
              : null}
          </p>
        </div>
      </section>

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What is missing
          </h2>
          <ul className="mt-6 list-disc space-y-3 pl-5 text-base leading-relaxed text-muted-foreground">
            {missing.map((m) => (
              <li key={m}>{m}</li>
            ))}
          </ul>
          <p className="mt-6">
            <Link
              href={`https://github.com/iogrid/iogrid/issues/${product.issue}`}
              className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
            >
              Follow the work
            </Link>
          </p>
        </div>
      </section>

      {children}

      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What you can use today
          </h2>
          <p className="mt-6 text-base leading-relaxed text-muted-foreground">
            The residential proxy: traffic through home connections, paid by the
            gigabyte.
          </p>
          <div className="mt-6 flex flex-wrap gap-3">
            <Link
              href={PRODUCTS.proxy.page}
              className="inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
            >
              See the proxy
            </Link>
          </div>
        </div>
      </section>
    </MarketingShell>
  );
}
