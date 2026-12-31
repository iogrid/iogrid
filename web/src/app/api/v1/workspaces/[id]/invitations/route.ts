/**
 * GET/POST /api/v1/workspaces/{id}/invitations: who was asked into a team and has not
 * come yet; to ask somebody in.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req);
}

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
