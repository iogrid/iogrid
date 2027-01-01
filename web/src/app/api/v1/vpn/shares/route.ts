/** GET /api/v1/vpn/shares, passed on to gateway-bff: the homes that people at our VPN go out through (docs/adr/0033). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
