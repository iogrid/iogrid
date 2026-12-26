/**
 * GET /api/v1/payments/<order>?workspace_id=<workspace>: what became of one order, for the buyer
 * who comes back from his payment on a device where nobody is signed in. The two ids stand in the
 * address he comes back to, and gateway-bff answers with the state and the number of tokens alone.
 * The ids are in no message of ours, for whoever has both can ask the same.
 */
import { NextResponse } from "next/server";

import { UUID } from "@/lib/uuid";

export const dynamic = "force-dynamic";

const said = (code: string, status: number) =>
  NextResponse.json({ code }, { status, headers: { "cache-control": "no-store" } });

export async function GET(req: Request, { params }: { params: Promise<{ id: string }> }): Promise<Response> {
  const { id } = await params;
  const workspace = new URL(req.url).searchParams.get("workspace_id") ?? "";
  if (!UUID.test(id) || !UUID.test(workspace)) return said("invalid_id", 400);
  const base = (process.env.IOGRID_GATEWAY_BFF_URL ?? "http://gateway-bff.iogrid.svc.cluster.local:8080").replace(/\/+$/, "");
  // Where the person is: gateway-bff counts the questions of somebody who is not signed in by that.
  const from = req.headers.get("x-forwarded-for");
  try {
    const answer = await fetch(`${base}/api/v1/payments/${id}?workspace_id=${workspace}`, {
      headers: from ? { "x-forwarded-for": from } : {},
      cache: "no-store",
      redirect: "error",
      signal: AbortSignal.timeout(5_000),
    });
    return new Response(await answer.text(), {
      status: answer.status,
      headers: { "content-type": "application/json", "cache-control": "no-store" },
    });
  } catch {
    return said("bff_unreachable", 502);
  }
}
