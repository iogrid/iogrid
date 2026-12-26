import type { Metadata, Route } from "next";
import { redirect } from "next/navigation";

import { auth } from "@/lib/auth";
import { MY } from "@/lib/door";
import { Outside } from "@/outside/frame";
import { Payment } from "./payment";

export const metadata: Metadata = {
  title: "Your payment",
  robots: { index: false, follow: false },
};

/**
 * Where Ping's page leads somebody back to who is not signed in on this device: he ordered on his
 * computer and paid on his mobile (src/middleware.ts). We do not know who he is. Whoever has the two
 * ids of that address reads what became of the order and its amount, and nothing else. Who is signed
 * in by now goes straight on to where he wanted to go.
 */
export default async function PaymentPage({
  searchParams,
}: {
  searchParams: Promise<{ callbackUrl?: string | string[] }>;
}) {
  const wanted = String((await searchParams).callbackUrl ?? "");
  const back = /^\/(?![/\\])/.test(wanted) ? wanted : MY.balance;
  if ((await auth())?.user) redirect(back as Route);
  return (
    <Outside>
      <Payment back={back} />
    </Outside>
  );
}
