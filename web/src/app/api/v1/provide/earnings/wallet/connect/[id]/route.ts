/** Same-origin way to gateway-bff: whether Ping has answered, his yes, his no. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}

export async function DELETE(req: NextRequest) {
  return proxyToBff(req);
}
