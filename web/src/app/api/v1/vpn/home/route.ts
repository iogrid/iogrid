/** GET /api/v1/vpn/home, passed on to gateway-bff: the VPN through a computer of one's own (docs/adr/0020). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
