/** PUT /api/v1/admin/network/stops: stops new free numbers from a network, or lets them come again. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function PUT(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
