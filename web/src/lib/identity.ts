import { AuthError } from "next-auth";

import { workloadHeader } from "@/lib/workload";

/** identity-svc says no to this sign-in; trying again does not help. */
export class SignInRefused extends AuthError {
  // One of the few types that NextAuth names in the address of the error page.
  static type = "AccessDenied" as const;
}

const UUID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

/** identity-svc inside the cluster; its address in tests and other set-ups. */
export function identityUrl(): string {
  return (
    process.env.IOGRID_IDENTITY_SVC_URL ||
    "http://identity-svc.iogrid.svc.cluster.local:8080"
  ).replace(/\/+$/, "");
}

/**
 * Finds or creates the person in identity-svc and returns the user's id there:
 * the only id that the other services know (workspaces, keys, machines). The
 * caller has proven that the address belongs to the person.
 *
 * `webId` is the id in the website's own table. A person who is new to
 * identity-svc gets it there too, so what is registered under it stays theirs.
 */
export async function signInAtIdentity(person: {
  kind: "magic_link" | "google";
  email: string;
  subject?: string;
  name?: string | null;
  picture?: string | null;
  webId?: string;
}): Promise<string> {
  const res = await fetch(`${identityUrl()}/internal/v1/users/sign-in`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${process.env.IOGRID_SERVICE_TOKEN ?? ""}`,
      "content-type": "application/json",
      ...(await workloadHeader("identity-svc")),
    },
    body: JSON.stringify({
      kind: person.kind,
      email: person.email,
      email_verified: true,
      subject: person.subject,
      name: person.name ?? "",
      picture: person.picture ?? "",
      web_id: UUID.test(person.webId ?? "") ? person.webId : undefined,
    }),
    redirect: "error", // it would take the tokens to another host
    signal: AbortSignal.timeout(10_000),
  });
  if (res.status === 409) {
    throw new SignInRefused("the address belongs to another Google account");
  }
  if (!res.ok) {
    throw new Error(`identity-svc answered ${res.status} to a sign-in`);
  }
  return ((await res.json()) as { id: string }).id;
}
