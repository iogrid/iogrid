import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

/** POST gives up an order that nobody has paid. */
export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
