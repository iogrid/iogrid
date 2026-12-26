import { howLong } from "@/lib/phones";
import type { CustomerCredit } from "@/lib/types";

/** How the page of the tokens says an amount of time and an amount of tokens. */
export const minutes = (n: number | bigint) => `${n.toLocaleString("en-US")} ${String(n) === "1" ? "minute" : "minutes"}`;

export const day = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

/** What a minute is paid for: phones first, for most people come for them. */
export const USES = "an iPhone in your browser or of an iPhone build";

/** For how long tokens are enough that somebody buys: for a phone it depends on how he uses it. */
export const atLeast = (n: number | bigint) => `${minutes(n)} of an iPhone build, or at least as long for a phone in your browser`;

/**
 * For how long an amount is enough. A phone has a cheap price after its first minutes, a build has not.
 * `begins`: what stands before "for", where the amount has to be named first.
 */
export function enoughFor(has: bigint, price: bigint, now: CustomerCredit | null, begins = "Enough"): string | null {
  if (price <= 0n) return null;
  const build = minutes(has / price);
  const phones = now?.runs?.filter((r) => r.phone).length ?? 0;
  const phone = now?.minutes && howLong(now.minutes.open ?? now.minutes.phone);
  if (!phone || (phone === build && now.minutes?.open === undefined)) return `${begins} for ${build} of ${USES}.`;
  const which = now.minutes?.open === undefined ? "a phone of “My phones”" : phones > 1 ? `your ${phones} open phones` : "your open phone";
  return `${begins} for ${phone} of ${which}, or for ${build} of an iPhone build.`;
}

/** The same amount as often as the units say. */
export const times = (unit: string, units: number) => (BigInt(unit) * BigInt(units)).toString();
