import type { Metadata } from "next";

import { Foot, Skip, TopLine } from "@/design";
import { type Query, signedIn, withQuery } from "@/lib/signed-in";
import { ConnectApp } from "./connect-app";

export const metadata: Metadata = {
  title: "Connect a program",
  robots: { index: false },
  referrer: "no-referrer",
};

/**
 * /connect/app?code=BCDF-GHJK: a program on somebody's own computer has opened it, or the person has typed
 * the address that the program shows (docs/adr/0023). Only for whoever is signed in (src/middleware.ts, and here
 * for a session that has ended); the way to the sign-in keeps the code.
 */
export default async function ConnectAppPage({ searchParams }: { searchParams: Promise<Query> }) {
  const query = await searchParams;
  const user = await signedIn(withQuery("/connect/app", query));
  const code = typeof query.code === "string" ? query.code.slice(0, 20) : "";
  return (
    <>
      <div className="io">
        <Skip />
        <TopLine me={user.name || user.email || "You"} />
      </div>
      <main id="page" tabIndex={-1} className="io one outline-none">
        <ConnectApp code={code} account={user.email ?? ""} />
        <Foot />
      </main>
    </>
  );
}
