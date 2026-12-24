/**
 * GET /api/v1/admin/abuse-queue — same-origin admin BFF proxy (#237): the
 * filter rules of antiabuse-svc.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
