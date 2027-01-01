import type { Metadata } from "next";
import { headers } from "next/headers";

import { BuyMonth } from "@/components/balance/month";
import { MAC_USES_MONTH } from "@/content/products";
import { androidVpnDownloadUrl, linuxVpnHasSign, macVpnDownloadUrl, windowsVpnDownloadUrl } from "@/lib/hosts";
import { signedIn } from "@/lib/signed-in";
import { deviceOf } from "@/lib/vpn";

export const metadata: Metadata = { title: "A month of the VPN" };

/** /balance/vpn: a month of the VPN from the balance, and its code for the devices. */
export default async function MonthPage() {
  const { id = "" } = await signedIn("/balance/vpn");
  const device = deviceOf((await headers()).get("user-agent") ?? "");
  const open = {
    mac: MAC_USES_MONTH && macVpnDownloadUrl() !== "",
    windows: windowsVpnDownloadUrl() !== "",
    android: androidVpnDownloadUrl() !== "",
    sign: linuxVpnHasSign(),
  };
  return <BuyMonth person={id} open={open} device={device} />;
}
