import type { Metadata, Route } from "next";
import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "Your payment",
  robots: { index: false, follow: false },
};

const BUTTON = "inline-flex items-center justify-center rounded-md px-4 py-2 text-sm font-medium transition-colors";

/**
 * Where Ping's page leads somebody back to who is not signed in on this device: he ordered on his
 * computer and paid on his mobile (src/middleware.ts). We do not know who he is, so the page is the
 * same for everybody and says nothing about an order, not even that there is one.
 */
export default async function PaymentPage({
  searchParams,
}: {
  searchParams: Promise<{ callbackUrl?: string | string[] }>;
}) {
  const wanted = String((await searchParams).callbackUrl ?? "");
  const callbackUrl = /^\/(?![/\\])/.test(wanted) ? wanted : "/customer/billing";
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Your payment"
        title="Thank you."
        subtitle="If you have paid, your payment is with Ping. You see the tokens in your balance on the device where you ordered, or here after you sign in."
      />
      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <p className="max-w-2xl text-foreground">
            If you have not paid, nothing was charged. After you sign in you can go on with the payment, or cancel the order.
          </p>
          <div className="mt-6 flex flex-wrap gap-3">
            <Link
              href={`/account?${new URLSearchParams({ callbackUrl })}` as Route}
              className={`${BUTTON} bg-foreground text-background hover:bg-foreground/90`}
            >
              Sign in
            </Link>
            <Link href="/" className={`${BUTTON} border border-border bg-background text-foreground hover:bg-muted`}>
              Back to ioGrid
            </Link>
          </div>
        </div>
      </section>
    </MarketingShell>
  );
}
