/** PUT /api/v1/admin/providers/{id}/stop: a computer gets nothing new, or works again. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function PUT(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
