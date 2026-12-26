import { browserApi } from "@/lib/api";
import { formatLedgerGrid, formatWhen } from "@/lib/format";
import type { EarningBuild, EarningBuildsPage, EarningState } from "@/lib/types";

export const BUILDS = "/api/v1/provide/earnings/builds";

/** Which builds and phones of the owner: all of them, those of one state, or of one payout. */
export interface Which {
  state?: EarningState;
  payout?: string;
}

/** The newest ones, page by page until it is `enough` or there are no more. */
export async function loadBuilds(
  which: Which,
  enough: (found: number, oldest: EarningBuild) => boolean,
): Promise<EarningBuildsPage> {
  const params = new URLSearchParams();
  if (which.state) params.set("state", which.state);
  if (which.payout) params.set("payout", which.payout);
  // A phone that runs moves to the top each time it earns, so one can come twice.
  const found = new Map<string, EarningBuild>();
  for (;;) {
    const query = params.toString();
    const page = await browserApi().get<EarningBuildsPage>(query ? `${BUILDS}?${query}` : BUILDS);
    for (const b of page.builds) if (!found.has(b.build_id)) found.set(b.build_id, b);
    const oldest = page.builds.at(-1);
    if (!page.more || !oldest || enough(found.size, oldest)) {
      return { builds: [...found.values()], more: page.more };
    }
    params.set("before", oldest.build_id);
  }
}

/** The newest builds and phones of the owner, at least all that ended after `since`. */
export async function buildsSince(since: number): Promise<EarningBuild[]> {
  const enough = (_: number, oldest: EarningBuild) => Date.parse(oldest.closed_at) < since;
  return (await loadBuilds({}, enough)).builds;
}

/**
 * What they earned after `since`, in the unit of the ledger. One that began before it
 * counts with its minutes after it: a phone can run for days.
 */
export function earnedSince(builds: EarningBuild[], since: number): string {
  let sum = 0;
  for (const b of builds) {
    // The ledger does not count these two either.
    if (b.state === "refunded" || b.state === "unknown") continue;
    const after = (Date.parse(b.closed_at) - since) / 60_000;
    if (after > 0) sum += Number(b.amount) * Math.min(1, after / b.minutes);
  }
  return String(Math.round(sum));
}

/** "1 build or phone", "3 builds and phones": the ledger counts both as builds. */
export function countOf(n: number): string {
  return n === 1 ? "1 build or phone" : `${n} builds and phones`;
}

/** Where the owner's share of a build or a phone is on its way to him. */
export function stateOf(b: EarningBuild): string {
  switch (b.state) {
    case "waiting":
      return `Can be paid out from ${formatWhen(b.waits_until ?? b.payable_from)}`;
    case "payable":
      return "Can be paid out";
    case "in_payout":
      return "On its way";
    case "paid":
      return "Paid";
    case "credited":
      return "In your balance";
    case "held":
      return "Held back while an account is looked at";
    case "refunded":
      return "Refunded to the customer";
    case "own":
      return "Your own order, earns nothing";
    case "several":
      return partsOf(b);
    default:
      return "Being checked";
  }
}

/** "0.85 GRID paid, 2.125 GRID can be paid out, 1.7 GRID from 06:59". */
function partsOf(b: EarningBuild): string {
  if (b.payable === undefined) {
    // billing-svc from before these fields.
    return b.paid === "0" ? "Nothing paid yet" : `${formatLedgerGrid(b.paid)} paid so far`;
  }
  const payable = Number(b.payable);
  const waiting = Number(b.waiting);
  const onItsWay = Number(b.in_payout);
  const paid = Number(b.paid);
  const credited = Number(b.credited ?? "0");
  const from = b.waits_until ? ` from ${formatWhen(b.waits_until)}` : "";
  const parts: [amount: number, where: string][] = [
    [paid, "paid"],
    [credited, "in your balance"],
    [onItsWay, "on its way"],
    [payable, "can be paid out"],
    [waiting, payable > 0 ? from.trim() : `can be paid out${from}`],
    [Number(b.amount) - paid - credited - onItsWay - payable - waiting, "held back"],
  ];
  return parts
    .filter(([amount]) => amount > 0)
    .map(([amount, where]) => `${formatLedgerGrid(String(amount))} ${where}`)
    .join(", ");
}
