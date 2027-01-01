/** GET /api/v1/me/wishes, passed on to gateway-bff: what the person asked to be told of when it opens. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
