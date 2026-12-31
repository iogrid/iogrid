/** /api/v1/customer/phones/[id]/tell: one mail when the phone begins, for which no computer is connected now (ADR 0017). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
