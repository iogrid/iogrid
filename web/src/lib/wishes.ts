import { headers } from "next/headers";

import { authLogger } from "@/lib/auth-logger";

/** What somebody leaves his address for: an invitation, or one mail on the day something opens. */
export type Wish = { mail: string } & ({ wants: string } | { what: string });

export type WishProblem = "address" | "many" | "away";

/**
 * Leaves an address with ioGrid, by way of gateway-bff. The answer is the same for every address,
 * and nothing is mailed to it: a person reads the list (docs/adr/0010-invited-only.md).
 */
export async function leaveWish(wish: Wish): Promise<WishProblem | undefined> {
  const base = (process.env.IOGRID_GATEWAY_BFF_URL ?? "http://gateway-bff.iogrid.svc.cluster.local:8080").replace(/\/+$/, "");
  // Where the person is, for the count of the questions from there.
  const from = (await headers()).get("x-forwarded-for");
  try {
    const { status } = await fetch(`${base}/api/v1${"what" in wish ? "/tell-me" : "/ask"}`, {
      method: "POST",
      headers: { "content-type": "application/json", ...(from ? { "x-forwarded-for": from } : {}) },
      body: JSON.stringify(wish),
      cache: "no-store",
      redirect: "error",
      signal: AbortSignal.timeout(5_000),
    });
    if (status === 202) return undefined;
    if (status === 400) return "address";
    if (status === 429) return "many";
    throw new Error(`the answer is ${status}`);
  } catch (cause) {
    authLogger.error(new Error("a wish was not written down", { cause }));
    return "away";
  }
}

export const wishMessage = (problem: WishProblem): string =>
  ({
    address: "This is not one mail address. Look at it once more.",
    many: "Too many addresses were left from here. Try it again in an hour.",
    away: "This does not work just now. Try it again in a minute.",
  })[problem];
