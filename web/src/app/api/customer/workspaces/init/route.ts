import { NextResponse } from "next/server";

import { auth } from "@/lib/auth";
import { identityUrl } from "@/lib/sign-in-mail";
import { workloadHeader } from "@/lib/workload";
import { LATER, SIGN_IN_AGAIN } from "@/lib/workspace-words";

/**
 * POST /api/customer/workspaces/init — the workspaces of whoever is signed in
 * (#232), and the one to begin with. identity-svc makes one at the first
 * sign-in; a person who has none any more gets a new one here.
 *
 *   200 {person, workspace_id, name, created, workspaces: [{id, name, created_at, own?}]}
 *   503 when web has no service token, 502 when identity-svc does not answer
 *
 * `message` of every other answer is for the page. Why it did not work stands in the log.
 */
export async function POST() {
  const session = await auth();
  if (!session?.user) {
    return NextResponse.json(
      { code: "unauthenticated", message: SIGN_IN_AGAIN },
      { status: 401 },
    );
  }

  const userId = (session.user as { id?: string }).id ?? "";
  if (!userId) {
    return failed(500, "no_user_id", "session is missing user id", SIGN_IN_AGAIN);
  }

  const serviceToken = process.env.IOGRID_SERVICE_TOKEN ?? "";
  if (!serviceToken) {
    return failed(503, "auto_init_unavailable", "IOGRID_SERVICE_TOKEN is not configured");
  }

  const baseHeaders: Record<string, string> = {
    "content-type": "application/json",
    authorization: `Bearer ${serviceToken}`,
    "x-iogrid-user-id": userId,
    ...(await workloadHeader("identity-svc")),
  };

  // 1) Look up existing workspaces. We prefer the JSON surface because
  //    it's stable across Connect-RPC re-codegens and the BFF doesn't
  //    bundle the protobuf runtime.
  const workspacesURL = `${identityUrl()}/v1/workspaces`;
  let listRes: Response;
  try {
    listRes = await fetch(workspacesURL, {
      method: "GET",
      headers: baseHeaders,
      redirect: "error", // it would take the tokens to another host
    });
  } catch (err) {
    return failed(502, "identity_unreachable", (err as Error).message);
  }
  if (listRes.status === 401 || listRes.status === 403) {
    return failed(401, "unauthenticated", "identity-svc rejected the service token", SIGN_IN_AGAIN);
  }
  if (!listRes.ok) {
    return failed(502, "list_failed", await said(listRes));
  }
  const listBody = (await listRes.json()) as {
    workspaces?: Array<Workspace & { owner_user_id?: string }>;
  };
  const existing = listBody.workspaces ?? [];
  if (existing.length > 0) {
    // The list starts with the newest. An invitation to somebody else's
    // workspace must not move a person out of their own.
    const own = existing.findLast((w) => w.owner_user_id === userId);
    const w = own ?? existing[0]!;
    return NextResponse.json({
      person: userId,
      workspace_id: w.id,
      name: w.name,
      created: false,
      workspaces: existing.map((w) => shown(w, w === own)).reverse(),
    });
  }

  // 2) Zero workspaces — create the default. Display name is the
  //    local-part of the user's email (truncated to 32 chars), or
  //    "Workspace" when no email is bound.
  const defaultName = workspaceNameFromEmail(session.user.email);
  let createRes: Response;
  try {
    createRes = await fetch(workspacesURL, {
      method: "POST",
      headers: baseHeaders,
      redirect: "error",
      body: JSON.stringify({ name: defaultName, plan: "FREE" }),
    });
  } catch (err) {
    return failed(502, "identity_unreachable", `on create: ${(err as Error).message}`);
  }
  if (!createRes.ok) {
    return failed(502, "create_failed", await said(createRes));
  }
  const created = (await createRes.json()) as Workspace;
  return NextResponse.json({
    person: userId,
    workspace_id: created.id,
    name: created.name,
    created: true,
    workspaces: [shown(created, true)],
  });
}

type Workspace = { id: string; name: string; created_at?: string };

/** `own`: it is the first one that belongs to the person, and what he earns is added there. */
const shown = ({ id, name, created_at }: Workspace, own: boolean) => ({
  id,
  name,
  created_at,
  ...(own && { own }),
});

function failed(status: number, code: string, reason: string, message = LATER): NextResponse {
  console.error(`the workspaces of whoever is signed in: ${code}: ${JSON.stringify(reason)}`);
  return NextResponse.json({ code, message }, { status });
}

/** What identity-svc has answered, for the log. */
async function said(res: Response): Promise<string> {
  return `${res.status} ${(await res.text().catch(() => "")).slice(0, 300)}`;
}

function workspaceNameFromEmail(email: string | null | undefined): string {
  const e = (email ?? "").trim();
  if (!e || !e.includes("@")) return "Workspace";
  const local = e.split("@")[0].slice(0, 32);
  return local || "Workspace";
}
