/** /api/v1/customer/programs: the programs of a workspace on other people's computers (docs/contracts/programs-v1.md). */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}

export async function POST(req: NextRequest) {
  return proxyToBff(req, { pass: ["idempotency-key"] });
}
