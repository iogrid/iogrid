import type { Metadata } from "next";

import { Logo } from "@/components/marketing-rich/Nav";
import { ThemeToggle } from "@/components/theme-toggle";
import { buildUrl } from "@/lib/hosts";

import { Demo } from "./demo";

export const metadata: Metadata = {
  title: "Try an app",
  description: "Try an iPhone app in the browser, with a link from its maker.",
  robots: { index: false, follow: false },
  referrer: "no-referrer",
};

/**
 * Where a link to a demo leads: /demo#<reference> (ADR 0006). The visitor and the app are
 * strangers to us, so this page has a stricter policy than the others (src/middleware.ts),
 * and nothing runs here that it does not need. That is also why its links are plain ones:
 * the next page must be loaded anew, with its own policy.
 */
export default function DemoPage() {
  return (
    <div className="flex min-h-dvh flex-col">
      <header className="border-b border-border">
        <div className="container-page flex h-14 items-center justify-between">
          {/* eslint-disable-next-line @next/next/no-html-link-for-pages */}
          <a
            href="/"
            aria-label="iogrid home"
            className="flex items-center gap-2 rounded-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Logo />
            <span className="text-lg font-extrabold tracking-tight">iogrid</span>
          </a>
          <ThemeToggle />
        </div>
      </header>
      <main className="flex-1">
        <Demo buildUrl={buildUrl()} />
        <noscript>
          <p className="container-page py-6">This page needs JavaScript: it shows a live picture.</p>
        </noscript>
      </main>
      <footer className="border-t border-border">
        <nav aria-label="Legal" className="container-page flex gap-6 py-4 text-sm text-muted-foreground">
          <a href="/privacy" className="underline-offset-4 hover:underline">
            Privacy
          </a>
          <a href="/terms" className="underline-offset-4 hover:underline">
            Terms
          </a>
        </nav>
      </footer>
    </div>
  );
}
