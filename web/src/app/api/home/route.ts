/**
 * GET /api/home?workspace_id=<id>&person=<id>: all that somebody has here, in one answer (lib/home/answer.ts).
 *
 * `person` is whom the page is about. When somebody else has signed in since in this browser, in another
 * tab, the answer is 403 and not what he has.
 */
import { NextRequest, NextResponse } from "next/server";

import { ApiError } from "@/lib/api";
import { auth } from "@/lib/auth";
import { proxyToBff } from "@/lib/bff-proxy";
import { homeOf, type Ask } from "@/lib/home/answer";

export const dynamic = "force-dynamic";

const ID = /^[0-9a-f-]{36}$/i;
const no = (status: number, code: string, message: string) => NextResponse.json({ code, message }, { status });

export async function GET(req: NextRequest) {
  const me = (await auth())?.user?.id;
  if (!me) return no(401, "unauthenticated", "sign in first");
  const person = req.nextUrl.searchParams.get("person");
  if (person && person !== me) return no(403, "other_person", "somebody else is signed in now");
  const workspace = req.nextUrl.searchParams.get("workspace_id") ?? "";
  if (!ID.test(workspace)) return no(400, "no_workspace", "workspace_id is missing");

  const ask: Ask = async <T>(path: string) => {
    const answer = await proxyToBff(new NextRequest(new URL(path, req.url), { headers: { accept: "application/json" } }));
    if (!answer.ok) throw new ApiError(answer.status, "refused", path);
    return (await answer.json()) as T;
  };
  return NextResponse.json(await homeOf(ask, workspace, me), { headers: { "cache-control": "no-store" } });
}
