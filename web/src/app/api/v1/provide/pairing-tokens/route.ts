/**
 * POST /api/v1/provide/pairing-tokens — same-origin BFF proxy (#859).
 *
 * Returns a single-use token for the signed-in user; /onboard puts it into the
 * install command. gateway-bff takes the owner from the session, not from here.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
