import type { Metadata } from "next";

import { ThroughHome } from "@/components/vpn/through-home";
import { signedIn } from "@/lib/signed-in";
import { VPN_PAGE } from "@/lib/vpn";

export const metadata: Metadata = { title: "Through my own home" };

/** /use/vpn: an iPhone, iPad or Mac goes into the internet through a computer of its owner at home. */
export default async function VpnPage() {
  await signedIn(VPN_PAGE);
  return <ThroughHome />;
}
