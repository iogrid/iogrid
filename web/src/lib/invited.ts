import type { JWT } from "next-auth/jwt";

import { authLogger } from "@/lib/auth-logger";
import { isClosed } from "@/lib/closed";
import { identityUrl } from "@/lib/sign-in-mail";
import { workloadHeader } from "@/lib/workload";

/** For how long a yes of identity-svc is good without a new question. */
const FRESH_MS = 30_000;
/** And for how long when identity-svc does not answer. */
const GRACE_MS = 5 * 60_000;

/** When identity-svc has last said yes, by the address. */
const yes = new Map<string, number>();

/**
 * The session as it is, or none: while the website is closed, only for an address
 * that is still invited. The session is a signed cookie for 30 days, so nothing
 * else would end it for somebody who was taken off the list, or who signed in
 * while the website was open.
 *
 * It asks about the address that was proven at the sign-in. A no is never kept, so
 * who is invited again comes in at once.
 */
export async function whileInvited(session: JWT | null): Promise<JWT | null> {
  if (!session || !isClosed()) return session;
  const email = session.email ?? "";
  const age = Date.now() - (yes.get(email) ?? -Infinity);
  if (age < FRESH_MS) return session;
  try {
    if (!(await isInvited(email))) {
      yes.delete(email);
      return null;
    }
    yes.set(email, Date.now());
    return session;
  } catch (cause) {
    authLogger.error(new Error("identity-svc does not say who is invited", { cause }));
    return age < GRACE_MS ? session : null;
  }
}

/** What identity-svc says about this address. */
export async function isInvited(email: string): Promise<boolean> {
  const { status } = await fetch(`${identityUrl()}/internal/v1/invited`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${process.env.IOGRID_SERVICE_TOKEN ?? ""}`,
      "content-type": "application/json",
      ...(await workloadHeader("identity-svc")),
    },
    body: JSON.stringify({ email }),
    redirect: "error", // it would take both tokens to another host
    signal: AbortSignal.timeout(3_000),
  });
  if (status !== 204 && status !== 403) throw new Error(`the answer is ${status}`);
  return status === 204;
}
