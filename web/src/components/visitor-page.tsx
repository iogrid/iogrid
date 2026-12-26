import * as React from "react";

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

function Logo() {
  return (
    <svg
      width="28"
      height="28"
      viewBox="0 0 64 64"
      fill="none"
      aria-hidden="true"
    >
      <g stroke="#4257F5" strokeWidth="2.5" strokeLinecap="round">
        <line x1="32" y1="10" x2="51.05" y2="21" />
        <line x1="51.05" y1="21" x2="51.05" y2="43" />
        <line x1="51.05" y1="43" x2="32" y2="54" />
        <line x1="32" y1="54" x2="12.95" y2="43" />
        <line x1="12.95" y1="43" x2="12.95" y2="21" />
        <line x1="12.95" y1="21" x2="32" y2="10" />
        <line x1="32" y1="10" x2="32" y2="54" strokeOpacity="0.55" />
        <line x1="51.05" y1="21" x2="12.95" y2="43" strokeOpacity="0.55" />
        <line x1="12.95" y1="21" x2="51.05" y2="43" strokeOpacity="0.55" />
      </g>
      <g fill="#4257F5">
        <circle cx="32" cy="10" r="3.5" />
        <circle cx="51.05" cy="21" r="3.5" />
        <circle cx="51.05" cy="43" r="3.5" />
        <circle cx="32" cy="54" r="3.5" />
        <circle cx="12.95" cy="43" r="3.5" />
        <circle cx="12.95" cy="21" r="3.5" />
      </g>
      <circle cx="32" cy="32" r="4.5" fill="#2EC78B" />
    </svg>
  );
}
