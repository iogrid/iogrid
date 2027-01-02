import type { Metadata } from "next";

import { Foot, Skip, TopLine } from "@/design";
import { auth } from "@/lib/auth";
import { CodeForComputer } from "./connect-computer";
import { ConnectMac } from "./connect-mac";

export const metadata: Metadata = {
  title: { absolute: "Connect a computer, ioGrid" },
  robots: { index: false },
};

/**
 * /connect — the program on a Mac opens it, at the end of the installer or with its icon at
 * the top of the screen (docs/adr/0011-a-mac-joins-without-the-terminal.md). What Mac it is
 * stands behind the "#", which no server sees. So this page does not send anybody to the
 * sign-in by itself: the part behind the "#" would be lost on the way.
 *
 * The application on a computer with Linux opens it too, and one without a browser shows the address /connect?code
 * (docs/contracts/earn-computer-v1.md).
 */
export default async function ConnectPage({ searchParams }: { searchParams: Promise<{ code?: string | string[] }> }) {
  const user = (await auth())?.user;
  const account = user ? { id: user.id ?? "", email: user.email ?? "" } : null;

  return (
    <>
      <div className="io">
        <Skip />
        <TopLine me={user ? user.name || user.email || "You" : null} bare={!user} />
      </div>
      <main id="page" tabIndex={-1} className="io one outline-none">
        {(await searchParams).code === undefined ? <ConnectMac account={account} /> : <CodeForComputer account={account} />}
        <Foot />
      </main>
    </>
  );
}
