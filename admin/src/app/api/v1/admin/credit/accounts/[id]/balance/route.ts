/** GET /api/v1/admin/credit/accounts/{id}/balance: a balance with its lines. gateway-bff writes down who has opened whose. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
