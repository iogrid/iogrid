/**
 * GET /api/v1/provide/earnings: what the user from the login earned with his
 * machines, by state, and his payouts (docs/adr/0009-providers-earn.md).
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
