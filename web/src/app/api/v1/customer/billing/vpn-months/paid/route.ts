import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

/** POST /customer/billing/vpn-months/paid: whether a month is paid with a fingerprint. */
export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
