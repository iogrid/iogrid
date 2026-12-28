/**
 * POST/DELETE /api/v1/invitations/{id}: yes, I join; no.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}

export async function DELETE(req: NextRequest) {
  return proxyToBff(req);
}
