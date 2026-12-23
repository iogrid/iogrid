import type { Metadata } from "next";
import Link from "next/link";
import { NotAvailableYet } from "@/components/marketing/not-available-yet";
import { PRODUCTS } from "@/content/products";

export const metadata: Metadata = {
  title: "iOS builds — in preparation",
  description:
    "Building customers' iOS apps on real Macs is in preparation and cannot be ordered yet.",
};

export default function IosBuildPage() {
  return (
    <NotAvailableYet
      product={PRODUCTS.iosBuild}
      title="Your iOS app, built on a real Mac."
      plan="Your own checks send the source of the app. A Mac with an Apple chip builds it in a virtual machine that is thrown away afterwards. You follow the log and download the finished app. You pay by the minute."
      missing={[
        "The finished app does not reach the customer yet.",
        "Private projects cannot be built yet.",
        "An app cannot be signed yet.",
        "There is no ready step yet that starts a build from the checks of your project.",
      ]}
    >
      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            You have a Mac?
          </h2>
          <p className="mt-6 text-base leading-relaxed text-muted-foreground">
            It can join the network today and share its connection.
          </p>
          <div className="mt-6 flex flex-wrap gap-3">
            <Link
              href="/onboard"
              className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
            >
              Become a Mac provider
            </Link>
          </div>
        </div>
      </section>
    </NotAvailableYet>
  );
}
