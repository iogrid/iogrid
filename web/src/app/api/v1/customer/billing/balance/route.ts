/**
 * GET /api/v1/customer/billing/balance?workspace_id=<id>, passed on to gateway-bff: the
 * tokens of a workspace, for everybody who belongs to it.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
