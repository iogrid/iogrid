import * as React from "react";

import { Logo } from "@/components/marketing-rich/Nav";
import { ThemeToggle } from "@/components/theme-toggle";

const target = "inline-flex min-h-11 min-w-11 items-center rounded-md focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring";

/**
 * The frame of a page for whoever has a link. The visitor is a stranger to us, so these pages
 * have a stricter policy than the others (src/middleware.ts), and nothing runs there that
 * they do not need. That is also why the links here are plain ones: the next page must be
 * loaded anew, with its own policy.
 */
export function VisitorPage({ children }: { children: React.ReactNode }) {
  return (
    // Where the demo has the whole screen (data-full), nothing of the website is there, also for a screen reader.
    <div className="group/page flex min-h-dvh flex-col pl-[env(safe-area-inset-left)] pr-[env(safe-area-inset-right)] pt-[env(safe-area-inset-top)]">
      <header className="border-b border-border group-has-[[data-full]]/page:hidden">
        <div className="container-page flex min-h-14 items-center justify-between">
          {/* eslint-disable-next-line @next/next/no-html-link-for-pages */}
          <a href="/" aria-label="iogrid home" className={`${target} gap-2`}>
            <Logo />
            <span className="text-lg font-extrabold tracking-tight">iogrid</span>
          </a>
          <ThemeToggle className="h-11 w-11" />
        </div>
      </header>
      <main className="flex-1">{children}</main>
      <footer className="border-t border-border pb-[env(safe-area-inset-bottom)] group-has-[[data-full]]/page:hidden">
        <nav aria-label="Legal" className="container-page flex gap-6 py-1 text-sm text-muted-foreground">
          <a href="/privacy" className={`${target} underline-offset-4 hover:underline`}>
            Privacy
          </a>
          <a href="/terms" className={`${target} underline-offset-4 hover:underline`}>
            Terms
          </a>
        </nav>
      </footer>
    </div>
  );
}
