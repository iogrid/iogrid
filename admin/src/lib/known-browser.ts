import { createHmac, timingSafeEqual } from "node:crypto";

import { cookies } from "next/headers";

/** So long after the last sign-in there. */
const DAYS = 180;

/**
 * A browser that has signed in with an address before asks for codes on another count at identity-svc: whoever
 * asks again and again for that address from elsewhere does not keep it out. The cookie holds a day and our seal over the day and the address, so
 * it says to nobody whose it is, and it opens nothing: the code in the mail does. web/ and admin/ have the same
 * copy, each with a cookie of its own (`name`).
 */
export async function rememberBrowser(name: string, email: string): Promise<void> {
  const until = Date.now() + DAYS * 86_400_000;
  const its = seal(name, email, until);
  if (!its) return;
  const options = { httpOnly: true, sameSite: "lax", secure: name.startsWith("__Host-"), path: "/" } as const;
  (await cookies()).set(name, `${until}.${its}`, { ...options, maxAge: DAYS * 86_400 });
}

export async function isKnownBrowser(name: string, email: string): Promise<boolean> {
  const [until = "", its = ""] = ((await cookies()).get(name)?.value ?? "").split(".");
  const right = /^[0-9]{13}$/.test(until) && Number(until) > Date.now() && seal(name, email, Number(until));
  return !!right && right.length === its.length && timingSafeEqual(Buffer.from(right), Buffer.from(its));
}

/** Nothing without our secret: then every browser is a new one. */
function seal(name: string, email: string, until: number): string | undefined {
  const secret = process.env.AUTH_SECRET || process.env.NEXTAUTH_SECRET;
  return secret && createHmac("sha256", secret).update(["known-browser", name, email, until].join("\n")).digest("base64url");
}
