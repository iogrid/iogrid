/** /api/v1/customer/phones/[id]/bring-back: takes the deletion of a phone back (ADR 0008). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
