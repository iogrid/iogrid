import type { Metadata } from "next";

import { ThemeToggle } from "@/components/theme-toggle";
import { auth } from "@/lib/auth";
import { ConnectMac } from "./connect-mac";

export const metadata: Metadata = {
  title: { absolute: "Connect this Mac — iogrid" },
  robots: { index: false },
};

/**
 * /connect — the program on a Mac opens it, at the end of the installer or with its icon at
 * the top of the screen (docs/adr/0011-a-mac-joins-without-the-terminal.md). What Mac it is
 * stands behind the "#", which no server sees. So this page does not send anybody to the
 * sign-in by itself: the part behind the "#" would be lost on the way.
 */
export default async function ConnectPage() {
  const user = (await auth())?.user;

  return (
    <main className="mx-auto max-w-2xl px-4 py-12 sm:px-6 sm:py-16">
      <div className="flex justify-end">
        <ThemeToggle />
      </div>
      <ConnectMac account={user ? { id: user.id ?? "", email: user.email ?? "" } : null} />
    </main>
  );
}
