import type { Metadata } from "next";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { Payment } from "./payment";

export const metadata: Metadata = {
  title: "Your payment",
  robots: { index: false, follow: false },
};

/**
 * Where Ping's page leads somebody back to who is not signed in on this device: he ordered on his
 * computer and paid on his mobile (src/middleware.ts). We do not know who he is. Whoever has the two
 * ids of that address reads what became of the order and its number of tokens, and nothing else.
 */
export default async function PaymentPage({
  searchParams,
}: {
  searchParams: Promise<{ callbackUrl?: string | string[] }>;
}) {
  const wanted = String((await searchParams).callbackUrl ?? "");
  return (
    <MarketingShell>
      <Payment back={/^\/(?![/\\])/.test(wanted) ? wanted : "/customer/billing"} />
    </MarketingShell>
  );
}
