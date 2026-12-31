/** POST /api/v1/provide/machines/{id}/other-computer: its owner says that it is not the one with the same name. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  return proxyToBff(req);
}
