/** /api/v1/customer/phones/[id]/apps/[app]: takes an app off a phone (ADR 0008). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function DELETE(req: NextRequest) {
  return proxyToBff(req);
}
