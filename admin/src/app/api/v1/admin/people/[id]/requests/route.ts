/** GET and POST /api/v1/admin/people/{id}/requests: what a person has asked about their data, and a new one. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}

export async function POST(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
