import type { Metadata, Viewport } from "next";

import { VisitorPage } from "@/components/visitor-page";
import { buildUrl } from "@/lib/hosts";

import { Demo } from "./demo";

export const metadata: Metadata = {
  title: "Try an app",
  description: "Try an app for iPhone or Android in the browser, with a link from its maker.",
  robots: { index: false, follow: false },
  referrer: "no-referrer",
  // From the Home Screen of a phone it runs without the bars of the browser.
  manifest: "/demo.webmanifest",
  appleWebApp: { capable: true, title: "App demo", statusBarStyle: "black-translucent" },
  other: { "apple-mobile-web-app-capable": "yes" },
};

/** Also behind the notch and the bar at the bottom. Nobody is kept from making the page larger. */
export const viewport: Viewport = { width: "device-width", initialScale: 1, viewportFit: "cover" };

/** Where a link to a demo leads: /demo#<reference> (ADR 0006). */
export default async function DemoPage({ searchParams }: { searchParams: Promise<Record<string, string | string[] | undefined>> }) {
  return (
    <VisitorPage>
      <Demo buildUrl={buildUrl()} own={"window" in (await searchParams)} />
      <noscript>
        <p className="container-page relative z-[60] py-6">This page needs JavaScript to show a live picture.</p>
      </noscript>
    </VisitorPage>
  );
}
