/** /api/v1/customer/builds/<id>/testflight: how far its app is on the way to TestFlight, and to send it (docs/contracts/builds-v1). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
