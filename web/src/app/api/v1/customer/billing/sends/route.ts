/**
 * Tokens to one's own wallet (docs/adr/0004-paying-for-builds.md, section 9), passed on to
 * gateway-bff, which checks that the person is an owner or admin of the workspace and says to
 * whose wallet they go: his own.
 *
 *   GET  ?workspace_id=<id>                         what he can send, and the last one
 *   POST {"id", "workspace_id", "amount", "wallet"} sends some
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
