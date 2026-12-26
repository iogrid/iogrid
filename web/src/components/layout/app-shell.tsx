import Link from "next/link";
import { ThemeToggle } from "@/components/theme-toggle";
import { START } from "@/lib/landing";
import { WalletProvider } from "@/lib/wallet";
import {
  PersonaSwitcher,
  type ConsumerPersona,
} from "./persona-switcher";
import { PersonaSidebar, type SectionNavItem } from "./persona-sidebar";
import { RememberSide } from "./remember-side";
import { WalletLink } from "./wallet-link";

export type { ConsumerPersona };

/**
 * App shell — two-column layout used by every consumer virtual app
 * (provider/customer/vpn/account).
 *
 *   ┌─────────────────────────────────────────────────────┐
 *   │ [ig] [Persona ▾]                 [wallet] [theme]   │   ← h-14
 *   ├──────────────┬──────────────────────────────────────┤
 *   │ section      │ content                              │
 *   │ sub-nav      │                                      │
 *   │              │                                      │
 *   └──────────────┴──────────────────────────────────────┘
 *
 * Founder picked Option A (#470): persona switch in the header
 * dropdown, single left pane for section sub-nav. Pattern: Linear
 * workspace switcher / Vercel project switcher.
 *
 * On a phone the sub-nav stands above the content, which has the
 * whole width.
 *
 * What somebody has stands at the top of each page, on a phone too, and
 * the page reads the same answer.
 */
export function AppShell({
  persona,
  title,
  items,
  email,
  children,
}: {
  persona: ConsumerPersona;
  title: string;
  items: SectionNavItem[];
  /** Who is signed in. Stands in the menu, for whoever has more than one address. */
  email?: string | null;
  children: React.ReactNode;
}) {
  return (
    <WalletProvider>
      <div className="flex min-h-screen flex-col bg-background text-foreground">
        {persona === "customer" || persona === "provider" ? <RememberSide side={persona} /> : null}
        <header className="flex h-14 items-center justify-between gap-2 border-b border-border bg-card px-3 sm:px-4">
          <div className="flex min-w-0 items-center gap-2 sm:gap-3">
            {/* Not a <Link>: START only sends on, and that would show an empty page on the way. */}
            {/* eslint-disable-next-line @next/next/no-html-link-for-pages */}
            <a
              href={START}
              // Begins with what is seen: who speaks to his computer says that.
              aria-label="ig, iogrid home"
              className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-primary-500 text-sm font-bold text-white transition hover:bg-primary-600"
            >
              ig
            </a>
            <PersonaSwitcher active={persona} email={email} />
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <WalletLink />
            <ThemeToggle />
          </div>
        </header>
        <div className="flex flex-1 flex-col overflow-hidden md:flex-row">
          <PersonaSidebar title={title} items={items} />
          <main className="flex-1 overflow-y-auto">{children}</main>
        </div>
      </div>
    </WalletProvider>
  );
}
