import { headers } from "next/headers";

import { authLogger } from "@/lib/auth-logger";

/** identity-svc inside the cluster; its address in tests and other set-ups. */
export function identityUrl(): string {
  return (
    process.env.IOGRID_IDENTITY_SVC_URL ||
    "http://identity-svc.iogrid.svc.cluster.local:8080"
  ).replace(/\/+$/, "");
}

/**
 * Whether a mail with a sign-in link may go to this address, or the page that
 * says why not: the answer of NextAuth's `signIn` before it makes the link and
 * mails it. web/ and admin/ have the same copy.
 *
 * identity-svc decides, alone: it counts the mails of the website, of the
 * console and its own, for all replicas. Its answer does not depend on whether
 * somebody has an account.
 *
 * Without an answer the website sends no mail: nobody could sign in with the
 * link, because that needs identity-svc too (`lib/identity.ts`). The console
 * needs it for nothing else, writes only to the administrators on its list, and
 * is where they see what is wrong, so there the mail goes out.
 */
export async function mayMailLink(
  email: string,
  place: "website" | "console",
): Promise<true | string> {
  try {
    // What the proxies in front of this app say about where the person is. Only
    // identity-svc knows how to read it.
    const forwardedFor = (await headers()).get("x-forwarded-for");
    const { status } = await fetch(`${identityUrl()}/internal/v1/sign-in-mails`, {
      method: "POST",
      headers: {
        authorization: `Bearer ${process.env.IOGRID_SERVICE_TOKEN ?? ""}`,
        "content-type": "application/json",
        ...(forwardedFor ? { "x-forwarded-for": forwardedFor } : {}),
      },
      body: JSON.stringify({ email, console: place === "console" }),
      signal: AbortSignal.timeout(5_000),
    });
    if (status === 204) return true;
    if (status === 429) return "/account?error=TooManyLinks";
    throw new Error(`the answer is ${status}`);
  } catch (cause) {
    authLogger.error(new Error("identity-svc has not counted a mail with a sign-in link", { cause }));
    return place === "console" || "/account?error=MailNotSent";
  }
}

/**
 * The status 429 for a program that asks for a link and gets JSON. A browser is
 * sent to the sign-in page, which says the same.
 */
export function withStatus(answer: Response): Response {
  const page = answer.headers.get("location") ?? "";
  return answer.status === 200 && page.includes("error=TooManyLinks")
    ? new Response(answer.body, { status: 429, headers: answer.headers })
    : answer;
}
