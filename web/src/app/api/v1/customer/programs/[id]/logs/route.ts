/** /api/v1/customer/programs/[id]/logs: what one copy has written, as text. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req, { back: ["iogrid-next", "iogrid-run", "x-content-type-options"] });
}
