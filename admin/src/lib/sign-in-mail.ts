import { headers } from "next/headers";

import { authLogger } from "@/lib/auth-logger";
import { workloadHeader } from "@/lib/workload";

/** identity-svc inside the cluster; its address in tests and other set-ups. */
export function identityUrl(): string {
  return (
    process.env.IOGRID_IDENTITY_SVC_URL ||
    "http://identity-svc.iogrid.svc.cluster.local:8080"
  ).replace(/\/+$/, "");
}

type Place = "website" | "console";

/**
 * Whether a link may be made for this address, or the page that says why not: the
 * answer of NextAuth's `signIn` before it makes the link and mails it. web/ and
 * admin/ have the same copy.
 *
 * identity-svc decides, alone: it counts the mails for each mailbox, for all
 * replicas, and those of the website, of the console and of the API each for
 * itself. Its answer does not depend on whether somebody has an account.
 *
 * Without an answer nobody gets a mail, at the console neither.
 */
export async function mayMailLink(email: string, place: Place): Promise<true | string> {
  try {
    const status = await askAboutMail("", { email, console: place === "console" });
    if (status === 204) return true;
    if (status === 429) return "/account?error=TooManyLinks";
    throw new Error(`the answer is ${status}`);
  } catch (cause) {
    authLogger.error(new Error("identity-svc has not counted a mail with a sign-in link", { cause }));
    return "/account?error=MailNotSent";
  }
}

/**
 * A mail that `mayMailLink` has counted. It keeps where the person is, for the
 * questions after the answer. web/ and admin/ have the same copy.
 */
export async function countedMail(email: string, place: Place) {
  const forwardedFor = await whereThePersonIs();
  const about = { email, console: place === "console" };
  return {
    /**
     * Whether the mail may leave. Asked after the answer, because that depends on
     * whether the address has an account: identity-svc counts the mails to all
     * other addresses for the caller too.
     */
    async leaves(): Promise<boolean> {
      try {
        const status = await askAboutMail("/leaves", about, forwardedFor);
        if (status === 204 || status === 429) return status === 204;
        throw new Error(`the answer is ${status}`);
      } catch (cause) {
        authLogger.error(new Error("identity-svc does not say whether a sign-in link may leave", { cause }));
        return false;
      }
    },
    /** The mail server did not take it, so it does not count. `left`: after `leaves`. */
    async failed(left: boolean): Promise<void> {
      try {
        const status = await askAboutMail("/failed", { ...about, left }, forwardedFor);
        if (status !== 204) throw new Error(`the answer is ${status}`);
      } catch (cause) {
        authLogger.error(new Error("identity-svc still counts a sign-in link that did not leave", { cause }));
      }
    },
  };
}

/**
 * What the proxies in front of this app say about where the person is. Only
 * identity-svc knows how to read it.
 */
async function whereThePersonIs(): Promise<string | null> {
  return (await headers()).get("x-forwarded-for");
}

async function askAboutMail(
  what: "" | "/leaves" | "/failed",
  about: { email: string; console: boolean; left?: boolean },
  forwardedFor?: string | null,
): Promise<number> {
  const { status } = await fetch(`${identityUrl()}/internal/v1/sign-in-mails${what}`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${process.env.IOGRID_SERVICE_TOKEN ?? ""}`,
      "content-type": "application/json",
      ...(await workloadHeader("identity-svc")),
      ...(forwardedFor ? { "x-forwarded-for": forwardedFor } : {}),
    },
    body: JSON.stringify(about),
    redirect: "error", // it would take both tokens to another host
    signal: AbortSignal.timeout(5_000),
  });
  return status;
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
