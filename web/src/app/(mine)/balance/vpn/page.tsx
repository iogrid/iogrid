import type { Metadata } from "next";

import { BuyMonth } from "@/components/balance/month";
import { macVpnDownloadUrl } from "@/lib/hosts";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "A month of the VPN" };

/** /balance/vpn: a month of the VPN from the balance, and its code for the devices. */
export default async function MonthPage() {
  await signedIn("/balance/vpn");
  return <BuyMonth mac={macVpnDownloadUrl() !== ""} />;
}
