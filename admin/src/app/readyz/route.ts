import { newClient } from "@/db/client";
import { signInTablesFound } from "@/db/sign-in-tables";

// Readiness: may this pod take over? 200 once its database has answered, has the
// tables of a sign-in and lets this login write them, 503 until then. So a version
// that cannot reach its database, or was given none, never replaces one that can.
//
// From then on it is 200 for good. All pods have the same database: when it is
// away for a moment no other pod could do better, and a 503 would only take the
// pages away that need no database. For the same reason nothing else is asked,
// such as gateway-bff. /healthz, the liveness, asks nobody at all: a restart
// brings no database back.
//
// web/ and admin/ have the same copy.
export const dynamic = "force-dynamic";

export async function GET() {
  const ready = newClient !== null && (await signInTablesFound(newClient));
  return new Response(ready ? "ready" : "the sign-in tables are not there yet", {
    status: ready ? 200 : 503,
    headers: { "content-type": "text/plain; charset=utf-8", "cache-control": "no-store" },
  });
}
