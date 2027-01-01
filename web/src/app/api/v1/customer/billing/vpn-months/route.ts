import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

/** POST /customer/billing/vpn-months: pays a month of the VPN from the balance, by the fingerprint of its code. */
export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
