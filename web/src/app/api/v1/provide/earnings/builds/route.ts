/**
 * GET /api/v1/provide/earnings/builds?state=&payout=&before=: the builds behind
 * those figures, the newest first, 50 at a time.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
