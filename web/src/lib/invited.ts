import type { JWT } from "next-auth/jwt";

import { authLogger } from "@/lib/auth-logger";
import { isClosed } from "@/lib/closed";
import { identityUrl } from "@/lib/sign-in-mail";
import { workloadHeader } from "@/lib/workload";

/** For how long a yes of identity-svc is good without a new question. */
const FRESH_MS = 30_000;
/** And for how long when identity-svc does not answer. */
const GRACE_MS = 5 * 60_000;

/** When identity-svc has last said yes, by the person and the address. */
const yes = new Map<string, number>();
/** Whose account is deleted. The id of such a person never comes back. */
const gone = new Set<string>();

const UUID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

/**
 * The session as it is, or none: when the account behind it is deleted, and while
 * the website is closed also when its address is not invited any more. The session
 * is a signed cookie for 30 days, so nothing else would end it for somebody who has
 * deleted the account on another device, who was taken off the list, or who signed
 * in while the website was open.
 *
 * It asks about the address that was proven at the sign-in. A no is never kept, so
 * who is invited again comes in at once. While the website is open and identity-svc
 * is away a session goes on: gateway-bff looks for itself before anything changes.
 */
export async function whileInvited(session: JWT | null): Promise<JWT | null> {
  if (!session) return session;
  const user = typeof session.uid === "string" && UUID.test(session.uid) ? session.uid : undefined;
  const closed = isClosed();
  if (user && gone.has(user)) return null;
  if (!closed && !user) return session;
  const email = session.email ?? "";
  const who = `${user ?? ""} ${email}`;
  const age = Date.now() - (yes.get(who) ?? -Infinity);
  if (age < FRESH_MS) return session;
  try {
    const says = await ask(email, user);
    if (user && says === "gone") gone.add(user);
    if (says === "gone" || (closed && says === "no")) {
      yes.delete(who);
      return null;
    }
    yes.set(who, Date.now());
    return session;
  } catch (cause) {
    authLogger.error(new Error("identity-svc does not say who is invited", { cause }));
    if (closed) return age < GRACE_MS ? session : null;
    yes.set(who, Date.now()); // not every page waits for a service that is away
    return session;
  }
}

/** Whether this address is on the list of the invited. */
export const isInvited = async (email: string) => (await ask(email)) === "yes";

/** What identity-svc says about this address, and about the account of the person whose session it is. */
async function ask(email: string, user?: string): Promise<"yes" | "no" | "gone"> {
  const res = await fetch(`${identityUrl()}/internal/v1/invited`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${process.env.IOGRID_SERVICE_TOKEN ?? ""}`,
      "content-type": "application/json",
      ...(await workloadHeader("identity-svc")),
    },
    body: JSON.stringify({ email, user }),
    redirect: "error", // it would take both tokens to another host
    signal: AbortSignal.timeout(3_000),
  });
  if (res.status === 204) return "yes";
  if (res.status !== 403) throw new Error(`the answer is ${res.status}`);
  const { code } = (await res.json().catch(() => ({}))) as { code?: string };
  return code === "gone" ? "gone" : "no";
}
