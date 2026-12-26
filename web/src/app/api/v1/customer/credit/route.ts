/**
 * GET /api/v1/customer/credit?workspace_id=<id>, passed on to gateway-bff: what a workspace
 * has at this moment, less the minutes of what runs now.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
