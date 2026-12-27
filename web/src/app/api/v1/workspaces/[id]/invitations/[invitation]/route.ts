/**
 * DELETE /api/v1/workspaces/{id}/invitations/{id}: takes an invitation back.
 */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function DELETE(req: NextRequest) {
  return proxyToBff(req);
}
