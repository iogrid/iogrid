/**
 * Buying tokens (docs/adr/0004-paying-for-builds.md, section 7), passed on to gateway-bff,
 * which checks that the person is an owner or admin of the workspace:
 *
 *   GET  ?workspace_id=<id>              what they cost, and the last purchases
 *        &returned=<id>                  and reads the payment of that one first
 *   POST {"id", "workspace_id", "units"} orders some; the answer says where to pay
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
