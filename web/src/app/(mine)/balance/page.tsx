import type { Metadata } from "next";

import { Balance } from "@/components/balance/balance";
import { type Query, signedIn, withQuery } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Balance" };

/** /balance: what I have, and what came in and went out. Buying and sending are one press away. */
export default async function BalancePage({ searchParams }: { searchParams: Promise<Query> }) {
  await signedIn(withQuery("/balance", await searchParams)); // which balance, as the link in a mail says
  return <Balance />;
}
