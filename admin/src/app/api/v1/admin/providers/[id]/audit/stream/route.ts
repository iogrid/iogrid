/**
 * GET /api/v1/admin/providers/{id}/audit/stream — same-origin SSE pass-through
 * of the transparency feed of one provider.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";
// Long-lived SSE — keep-alive frames keep the connection open.
export const maxDuration = 300;

export async function GET(req: NextRequest) {
  return proxyToBff(req, { stream: true, extraRoles: ["ADMIN"] });
}
