/** POST /api/v1/customer/connect: the answer of a person to a program that wants a key (docs/adr/0023). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
