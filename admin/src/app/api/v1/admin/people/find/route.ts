/** POST /api/v1/admin/people/find {mail}: who is behind exactly this address. It stands in the body, so in no address and no log. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  return proxyToBff(req, { extraRoles: ["ADMIN"] });
}
