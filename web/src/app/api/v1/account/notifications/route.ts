/**
 * /api/v1/account/notifications: which mails somebody wants.
 *
 * GET  200 {"prefs": {"computer_silent": {"email": false}} | null}
 * POST {"prefs": {...}} 204: these take the place of all that were there.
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
