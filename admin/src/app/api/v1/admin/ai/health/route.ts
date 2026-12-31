/** GET /api/v1/admin/ai/health: how many calls for AI were answered, and how fast, against the goals. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
