/** DELETE /api/v1/vpn/shares/[id], passed on to gateway-bff: nobody goes out through this home any more, at once. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function DELETE(req: NextRequest) {
  return proxyToBff(req);
}
