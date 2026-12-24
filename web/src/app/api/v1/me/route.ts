/**
 * GET /api/v1/me — same-origin BFF proxy (issue #289).
 *
 * GET → gateway-bff `GetMe` (returns identity-svc claims + bound identifiers).
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
