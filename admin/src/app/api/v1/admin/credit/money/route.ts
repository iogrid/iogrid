/**
 * GET  /api/v1/admin/credit/money: money that came to our wallet and waits for a person.
 * POST /api/v1/admin/credit/money: writes some down, once for each transaction.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}

export async function POST(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
