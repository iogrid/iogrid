/**
 * POST /api/v1/providers/list — wraps the Connect-RPC method ListProviders of
 * providers-svc (#237), which gateway-bff does not serve.
 *
 * The body is forwarded verbatim (`{}` for "list all"); the response
 * is the Connect-RPC JSON envelope `{ providers: [...] }`.
 */
import { NextRequest, NextResponse } from "next/server";

import { isAdminEmail } from "@/lib/admin-emails";
import { auth } from "@/lib/auth";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  const session = await auth();
  if (!session?.user) {
    return NextResponse.json(
      { code: "unauthenticated", message: "sign in first" },
      { status: 401 },
    );
  }
  // Also here and not only in the middleware: this is where a request gets the
  // ADMIN role.
  if (!isAdminEmail(session.user.email)) {
    return NextResponse.json(
      { code: "forbidden", message: "not an administrator" },
      { status: 403 },
    );
  }
  const userId = (session.user as { id?: string }).id ?? "";
  if (!userId) {
    return NextResponse.json(
      { code: "no_user_id", message: "session is missing user id" },
      { status: 500 },
    );
  }

  const upstreamBase =
    process.env.IOGRID_PROVIDERS_RPC_URL ??
    "http://providers-svc.iogrid.svc.cluster.local:8080";
  const serviceToken = process.env.IOGRID_SERVICE_TOKEN ?? "";
  if (!upstreamBase || !serviceToken) {
    return NextResponse.json(
      {
        code: "bff_proxy_unavailable",
        message: "providers-rpc proxy not configured",
      },
      { status: 503 },
    );
  }

  const upstreamURL =
    upstreamBase.replace(/\/$/, "") +
    "/iogrid.providers.v1.ProviderRegistrationService/ListProviders";

  const session_user = session.user as {
    email?: string | null;
    roles?: string[];
    role?: string;
  };
  const sessionRoles: string[] = Array.isArray(session_user.roles)
    ? session_user.roles
    : session_user.role
      ? [session_user.role]
      : [];
  // Always assert ADMIN — providers-svc.ListProviders rejects non-admin
  // callers. The merged set lets a session that's already ADMIN avoid
  // a duplicate entry.
  const roles = Array.from(new Set([...sessionRoles, "ADMIN"]));

  const outHeaders: Record<string, string> = {
    authorization: `Bearer ${serviceToken}`,
    "content-type": "application/json",
    "x-iogrid-user-id": userId,
    "x-iogrid-user-roles": roles.join(","),
  };
  if (session_user.email) {
    outHeaders["x-iogrid-user-email"] = session_user.email;
  }

  let body: string;
  try {
    body = await req.text();
    if (!body) body = "{}";
  } catch {
    body = "{}";
  }

  let upstream: Response;
  try {
    upstream = await fetch(upstreamURL, {
      method: "POST",
      headers: outHeaders,
      body,
      cache: "no-store",
    });
  } catch (err) {
    return NextResponse.json(
      {
        code: "providers_rpc_unreachable",
        message: `providers-svc unreachable: ${(err as Error).message}`,
      },
      { status: 502 },
    );
  }

  // A 204 has no body, not even an empty one: Response refuses it.
  const text = [204, 205, 304].includes(upstream.status) ? null : await upstream.text();
  const headers = new Headers();
  const ct = upstream.headers.get("content-type");
  if (ct) headers.set("content-type", ct);
  return new Response(text, {
    status: upstream.status,
    statusText: upstream.statusText,
    headers,
  });
}
