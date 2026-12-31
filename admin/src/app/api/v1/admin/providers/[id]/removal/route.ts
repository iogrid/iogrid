/** POST /api/v1/admin/providers/{id}/removal: a computer that is gone leaves the list. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
