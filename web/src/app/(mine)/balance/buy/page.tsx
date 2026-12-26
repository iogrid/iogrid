import type { Metadata } from "next";

import { Buy } from "@/components/balance/buy";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Buy GRID" };

/** /balance/buy: how many, and to Ping's page. Whoever comes with a number (?units=50) finds it there. */
export default async function BuyPage({ searchParams }: { searchParams: Promise<{ units?: string | string[] }> }) {
  await signedIn("/balance/buy");
  const { units } = await searchParams;
  return <Buy units={typeof units === "string" && /^[1-9]\d{0,8}$/.test(units) ? Number(units) : undefined} />;
}
