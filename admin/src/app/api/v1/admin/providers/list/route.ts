/** POST /api/v1/admin/providers/list: all computers. gateway-bff writes the look into the log of acts and asks providers-svc. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
