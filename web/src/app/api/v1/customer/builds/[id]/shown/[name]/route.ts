/** /api/v1/customer/builds/<id>/shown/<name>: a film or a picture. A browser asks for a film part by part. */
import { NextRequest } from "next/server";

import { proxyToBff } from "@/lib/bff-proxy";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  return proxyToBff(req, { stream: true, pass: ["range", "if-range", "if-none-match"] });
}
