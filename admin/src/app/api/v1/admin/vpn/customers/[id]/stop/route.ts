/** /api/v1/admin/vpn/customers/{id}/stop: whether the VPN of a customer is stopped; PUT stops it or lifts that. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}

export async function PUT(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
