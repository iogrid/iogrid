import type { Metadata, Route } from "next";
import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "You are signed out",
  robots: { index: false, follow: false },
};

const BUTTON = "inline-flex items-center justify-center rounded-md px-4 py-2 text-sm font-medium transition-colors";

/** Where "Sign out" leads: it says that it worked, and how to come back. */
export default function SignedOutPage() {
  return (
    <MarketingShell>
      <PageHero title="You are signed out." subtitle="On this device nobody sees your workspace now, until you sign in again." />
      <section className="border-b border-border">
        <div className="mx-auto flex max-w-3xl flex-wrap gap-3 px-6 py-16">
          <Link href={"/account" as Route} className={`${BUTTON} bg-foreground text-background hover:bg-foreground/90`}>
            Sign in again
          </Link>
          <Link href="/" className={`${BUTTON} border border-border bg-background text-foreground hover:bg-muted`}>
            Back to ioGrid
          </Link>
        </div>
      </section>
    </MarketingShell>
  );
}
