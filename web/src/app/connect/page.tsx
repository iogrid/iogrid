import type { Metadata } from "next";

import { Foot, Skip, TopLine } from "@/design";
import { auth } from "@/lib/auth";
import { ConnectMac } from "./connect-mac";

export const metadata: Metadata = {
  title: { absolute: "Connect this Mac, ioGrid" },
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
    <>
      <div className="io">
        <Skip />
        <TopLine me={user ? user.name || user.email || "You" : null} bare={!user} />
      </div>
      <main id="page" tabIndex={-1} className="io one outline-none">
        <ConnectMac account={user ? { id: user.id ?? "", email: user.email ?? "" } : null} />
        <Foot />
      </main>
    </>
  );
}
