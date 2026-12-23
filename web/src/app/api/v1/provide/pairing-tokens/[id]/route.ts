/**
 * GET /api/v1/provide/pairing-tokens/{id} — same-origin BFF proxy (#859).
 *
 * What became of an install command: unused, expired, or the machine that used
 * it. gateway-bff answers only the user who asked for the command.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
