/** PUT /api/v1/admin/providers/{id}/build-trust: the answer to an owner who asked for the check of his Mac. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function PUT(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
