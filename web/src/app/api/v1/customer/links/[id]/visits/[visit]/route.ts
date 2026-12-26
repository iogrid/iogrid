/** /api/v1/customer/links/[id]/visits/[visit]: the end of one phone that a link has started (ADR 0006). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function DELETE(req: NextRequest) {
  return proxyToBff(req);
}
