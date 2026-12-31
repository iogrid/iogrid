/** DELETE /api/v1/vpn/home/devices/[id], passed on to gateway-bff: the device gets out no more, at once. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function DELETE(req: NextRequest) {
  return proxyToBff(req);
}
