import type { Metadata } from "next";

import { SendPage } from "@/components/balance/send";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Send to my wallet" };

/** /balance/send: out of the balance, to the wallet that is his own. */
export default async function Send() {
  const { id } = await signedIn("/balance/send");
  return <SendPage person={id} />;
}
