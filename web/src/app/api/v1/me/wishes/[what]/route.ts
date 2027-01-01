/** DELETE /api/v1/me/wishes/{what}, passed on to gateway-bff: he does not want that mail any more. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function DELETE(req: NextRequest) {
  return proxyToBff(req);
}
