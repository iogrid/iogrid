import type { Metadata } from "next";

import { Balance } from "@/components/balance/balance";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Balance" };

/** /balance: what I have, and what came in and went out. Buying and sending are one press away. */
export default async function BalancePage() {
  await signedIn("/balance");
  return <Balance />;
}
