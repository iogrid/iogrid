import { headers } from "next/headers";
import { after } from "next/server";

import { authLogger } from "@/lib/auth-logger";
import { workloadHeader } from "@/lib/workload";

/** identity-svc inside the cluster; its address in tests and other set-ups. */
export function identityUrl(): string {
  return (
    process.env.IOGRID_IDENTITY_SVC_URL ||
    "http://identity-svc.iogrid.svc.cluster.local:8080"
  ).replace(/\/+$/, "");
}

export type Place = "website" | "console";

/** The mails that identity-svc has counted before the answer, by the request. */
const countedBefore = new WeakSet<object>();

/**
 * Whether a link may be made for this address, or the page that says why not: the
 * answer of NextAuth's `signIn` before it makes the link and mails it. web/ and
 * admin/ have the same copy.
 *
 * identity-svc decides, alone: it counts the mails to each address, for all
 * replicas, and those of the website, of the console and of the API each for
 * itself. Its answer does not depend on whether somebody has an account.
 *
 * Without an answer nobody gets a mail, at the console neither.
 */
export async function mayMailLink(email: string, place: Place): Promise<true | string> {
  try {
    const request = await headers();
    const asked = askAboutMail("", { email, console: place === "console" }, request);
    // When the pod is told to end meanwhile, Next.js waits until `lib/link-mail.ts`
    // has the mail, also for a person who has gone.
    after(asked.then(() => seconds(1), () => {}));
    const status = await asked;
    if (status === 429) return "/account?error=TooManyLinks";
    if (status !== 204 && status !== 202) throw new Error(`the answer is ${status}`);
    if (status === 204) countedBefore.add(request);
    return true;
  } catch (cause) {
    authLogger.error(new Error("identity-svc does not say whether a sign-in link may be made", { cause }));
    return "/account?error=MailNotSent";
  }
}

export const seconds = (n: number) => new Promise<void>((resolve) => setTimeout(resolve, n * 1_000));

/** A mail after `mayMailLink`, in the same request. web/ and admin/ have the same copy. */
export async function countedMail(email: string, place: Place) {
  const request = await headers();
  const about = { email, console: place === "console" };
  let counted: "before" | "after" | undefined = countedBefore.has(request) ? "before" : undefined;
  return {
    /**
     * Whether the mail may leave. What is not counted yet, identity-svc is asked
     * about again. Only after the answer: that depends on who has an account.
     */
    async leaves(): Promise<boolean> {
      if (counted) return true;
      const status = await askAboutMail("/leaves", about, request);
      if (status !== 204 && status !== 429) throw new Error(`the answer is ${status}`);
      if (status === 204) counted = "after";
      return status === 204;
    },
    /** The mail has not left, so it does not count. */
    async failed(): Promise<void> {
      if (!counted) return;
      try {
        const status = await askAboutMail("/failed", { ...about, counted: counted === "before" }, request);
        if (status !== 204) throw new Error(`the answer is ${status}`);
      } catch (cause) {
        authLogger.error(new Error("identity-svc still counts a sign-in link that did not leave", { cause }));
      }
    },
  };
}

/**
 * Asks with what the proxies in front of this app say about where the person is.
 * Only identity-svc knows how to read it.
 */
async function askAboutMail(
  what: "" | "/leaves" | "/failed",
  about: { email: string; console: boolean; counted?: boolean },
  request: { get(name: string): string | null },
): Promise<number> {
  const forwardedFor = request.get("x-forwarded-for");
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
