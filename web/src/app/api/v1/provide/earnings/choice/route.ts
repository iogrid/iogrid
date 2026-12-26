/** Same-origin way to gateway-bff: where what an owner earns goes, his balance or his wallet. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function PUT(req: NextRequest) {
  return proxyToBff(req);
}
