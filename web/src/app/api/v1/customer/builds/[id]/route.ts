/** /api/v1/customer/builds/<id>: one build, with its film and pictures (docs/contracts/builds-v1). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}
