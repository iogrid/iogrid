import { randomBytes } from "node:crypto";

import { CredentialsSignin } from "next-auth";
import { cookies, headers } from "next/headers";

import { plainAddress } from "@/lib/address";
import { authLogger } from "@/lib/auth-logger";
import { siteUrl } from "@/lib/hosts";
import { isKnownBrowser, rememberBrowser } from "@/lib/known-browser";
import { identityUrl } from "@/lib/sign-in-mail";
import { workloadHeader } from "@/lib/workload";

/** How long a code is good; identity-svc decides it, and the mail says it too. */
export const CODE_MINUTES = 10;

export type CodeProblem = "address" | "digits" | "many" | "away" | "wrong" | "old" | "tries";

/** NextAuth's word for a sign-in that does not work, with ours for the reason. */
export class CodeRefused extends CredentialsSignin {
  constructor(readonly code: CodeProblem) {
    super();
  }
}

/** Who asked for a code in this browser: what its cookie says. */
export interface Asked {
  email: string;
  /** The secret that the code is good with. It is in the cookie and in no page. */
  browser: string;
  /** When, in milliseconds. */
  at: number;
  /** The address has a place on the list of who asked for an invitation. */
  listed?: boolean;
}

/**
 * Whether people sign in with a code here. identity-svc knows, which makes the codes
 * and has them mailed, so the website has no setting for it. Its last answer is good
 * for a minute, and when it is away for as long as that lasts.
 */
export async function signsInByCode(): Promise<boolean> {
  if (!process.env.DATABASE_URL && !process.env.DATABASE_BINDING_DIR) return false; // as for a link
  if (Date.now() - last.at < 60_000) return last.yes;
  try {
    const status = await ask("GET", "", undefined, 3_000);
    if (status !== 204 && status !== 404) throw new Error(`the answer is ${status}`);
    last = { yes: status === 204, at: Date.now() };
  } catch (cause) {
    authLogger.error(new Error("identity-svc does not say whether there are sign-in codes", { cause }));
  }
  return last.yes;
}
let last = { yes: false, at: -Infinity };

/**
 * Has a code mailed and remembers in a cookie that this browser has asked. The
 * answer is the same for every address: identity-svc decides after it whether a mail
 * leaves.
 */
export async function askForCode(typed: string, listed?: boolean): Promise<CodeProblem | undefined> {
  let email: string;
  try {
    email = plainAddress(typed);
  } catch {
    return "address";
  }
  const browser = (await asked())?.browser ?? randomBytes(32).toString("base64url");
  const status = await answer("POST", "", { email, browser, known: await isKnownBrowser(knownName(), email) });
  if (status === 202) {
    const value = Buffer.from(JSON.stringify({ email, browser, at: Date.now(), ...(listed && { listed }) } satisfies Asked));
    (await cookies()).set(cookieName(), value.toString("base64url"), { ...cookie(), maxAge: CODE_MINUTES * 60 });
    return undefined;
  }
  return status === 400 ? "address" : status === 429 ? "many" : "away";
}

/** Uses the code up. The address is proven when it returns one. */
export async function redeemCode(typed: string): Promise<{ email: string } | { problem: CodeProblem }> {
  const code = digits(typed);
  if (!code) return { problem: "digits" };
  const who = await asked();
  if (!who) return { problem: "old" };
  const status = await answer("POST", "/use", { email: who.email, browser: who.browser, code });
  if (status === 204) {
    await rememberBrowser(knownName(), who.email);
    return { email: who.email };
  }
  const problems: Record<number, CodeProblem> = { 403: "wrong", 410: "old", 429: "tries" };
  return { problem: problems[status] ?? "away" };
}

/**
 * Has NextAuth signed nobody in, without throwing? For a fault of its settings it leads to its own address,
 * and for some others to the page for errors. The page that the person wanted may have any address.
 */
export function ledToFault(to: string): boolean {
  const { pathname, searchParams } = new URL(to, "https://iogrid.org");
  return pathname === "/api/auth/callback/code" || (pathname === "/in" && searchParams.has("error"));
}

/** Six digits, however somebody has typed or pasted them: "123 456", "123-456". */
export function digits(typed: string): string | undefined {
  const code = typed.normalize("NFKC").replace(/[\s\p{Pd}\p{Cf}]/gu, "");
  return /^[0-9]{6}$/.test(code) ? code : undefined;
}

/** Who asked for a code in this browser less than ten minutes ago. */
export async function asked(): Promise<Asked | undefined> {
  const value = (await cookies()).get(cookieName())?.value;
  if (!value) return undefined;
  try {
    const { email, browser, at, listed } = JSON.parse(Buffer.from(value, "base64url").toString()) as Asked;
    const age = Date.now() - at;
    if (!(age >= 0 && age < CODE_MINUTES * 60_000) || !/^[\w-]{43}$/.test(browser)) return undefined;
    return { email: plainAddress(email), browser, at, ...(listed === true && { listed }) };
  } catch {
    return undefined; // somebody else's
  }
}

/** After the sign-in, or for another address: the page asks for one again. */
export async function forgetCode(): Promise<void> {
  (await cookies()).set(cookieName(), "", { ...cookie(), maxAge: 0 });
}

/**
 * With "__Host-" no other website of our domain can put its own there. A browser
 * takes such a cookie only over https.
 */
const cookieName = () => (isHttps() ? "__Host-iogrid-code" : "iogrid-code");
/** See `lib/known-browser.ts`. */
const knownName = () => cookieName().replace(/code$/, "known");
const cookie = () => ({ httpOnly: true, sameSite: "lax", secure: isHttps(), path: "/" }) as const;
const isHttps = () => siteUrl().startsWith("https:");

/** The status, or 503 when there is none. */
async function answer(method: string, what: "" | "/use", about: object): Promise<number> {
  try {
    const status = await ask(method, what, about, 9_000);
    if (status >= 500) throw new Error(`the answer is ${status}`);
    return status;
  } catch (cause) {
    authLogger.error(new Error(`identity-svc does not ${what ? "check" : "send"} a sign-in code`, { cause }));
    return 503;
  }
}

async function ask(method: string, what: "" | "/use", about: object | undefined, wait: number): Promise<number> {
  // Where the person is, for the count of the questions from there.
  const forwardedFor = (await headers()).get("x-forwarded-for");
  const { status } = await fetch(`${identityUrl()}/internal/v1/sign-in-codes${what}`, {
    method,
    headers: {
      authorization: `Bearer ${process.env.IOGRID_SERVICE_TOKEN ?? ""}`,
      "content-type": "application/json",
      ...(await workloadHeader("identity-svc")),
      ...(forwardedFor ? { "x-forwarded-for": forwardedFor } : {}),
    },
    body: about && JSON.stringify(about),
    cache: "no-store",
    redirect: "error", // it would take both tokens to another host
    signal: AbortSignal.timeout(wait),
  });
  return status;
}
