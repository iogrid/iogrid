/**
 * GET /api/v1/provide/earnings: what the user from the login earned with his
 * machines, by state, and his payouts (docs/adr/0009-providers-earn.md).
 *
 * `?person=<id>` is for a page that adds them to something else: whom it is about. When somebody
 * else has signed in since in this browser, in another tab, it gets 403 and not his earnings.
 */
import { NextRequest, NextResponse } from "next/server";

import { auth } from "@/lib/auth";
import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  const person = req.nextUrl.searchParams.get("person");
  if (person && person !== (await auth())?.user?.id) {
    return NextResponse.json({ code: "other_person", message: "somebody else is signed in now" }, { status: 403 });
  }
  return proxyToBff(req);
}
