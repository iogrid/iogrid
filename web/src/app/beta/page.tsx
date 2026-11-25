import type { Metadata } from "next";
import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "Private beta",
  robots: { index: false, follow: true },
  description: "The ioGrid console is in private beta. Contact us for access.",
};

/**
 * Destination of every app entry point while IOGRID_PRIVATE_BETA=true
 * (see src/middleware.ts): the control plane is off, so a sign-in would
 * only end in an error.
 */
export default function BetaPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Private beta"
        title="ioGrid is in private beta."
        subtitle="The console is open to invited customers and providers only. Tell us what you want to run or share, and we will get back to you."
      />
      <section className="border-b border-border">
        <div className="mx-auto flex max-w-3xl flex-wrap gap-3 px-6 py-16">
          <a
            href="https://manassa.om/#contact"
            className="inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
          >
            Contact us
          </a>
          <Link
            href="/"
            className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
          >
            Back to ioGrid
          </Link>
        </div>
      </section>
    </MarketingShell>
  );
}
