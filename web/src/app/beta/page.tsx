import type { Metadata, Route } from "next";
import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";
import { ASK_FOR_INVITATION } from "@/content/products";

export const metadata: Metadata = {
  title: "Private beta",
  robots: { index: false, follow: true },
  description: "The ioGrid console is in private beta. Contact us for access.",
};

/**
 * Where every page of the app leads somebody without a session while the website
 * is closed (src/middleware.ts), and where people with an invitation go on to the
 * sign-in, and back to the page they came for.
 */
export default async function BetaPage({
  searchParams,
}: {
  searchParams: Promise<{ callbackUrl?: string | string[] }>;
}) {
  const wanted = String((await searchParams).callbackUrl ?? "");
  const callbackUrl = wanted.startsWith("/") ? wanted : "/customer";
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Private beta"
        title="ioGrid is open by invitation."
        subtitle="Who has an invitation signs in. No invitation yet? Tell us what you want to run, or which Mac you want to add and how much memory it has, and we will get back to you."
      />
      <section className="border-b border-border">
        <div className="mx-auto flex max-w-3xl flex-wrap gap-3 px-6 py-16">
          <a
            href={ASK_FOR_INVITATION}
            className="inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
          >
            Ask for an invitation
          </a>
          <Link
            href={`/account?${new URLSearchParams({ callbackUrl })}` as Route}
            className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
          >
            I have an invitation: sign in
          </Link>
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
