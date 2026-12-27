import type { HomeMac } from "@/lib/home/answer";
import { small } from "@/lib/home/macs";
import type { ServiceKey } from "@/lib/services";

/** What of somebody else runs on my computers for one service now: "one now, on Mac mini". Undefined: nothing. */
export function runsNow(key: ServiceKey, macs: HomeMac[] | null): string | undefined {
  const on = (macs ?? []).flatMap((m) => m.now.filter((r) => !r.own && (r.program ? "computers" : r.phone ? "phones" : "builds") === key).map(() => m.name));
  if (on.length === 0) return undefined;
  const where = new Set(on).size === 1 ? `on ${on[0]}` : key === "computers" ? "on my computers" : "on my Macs";
  return `${small(on.length)} now, ${where}`;
}
