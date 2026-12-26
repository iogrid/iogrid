import { formatLedgerGrid } from "@/lib/format";
import { listed } from "@/lib/machine";
import type { EarningBuild, RunningNow } from "@/lib/types";

// What runs on the owner's machines now, minute by minute. The ledger books a phone every few
// minutes and a build at its end, so for the time between the page counts what is not there yet.

export const NOTHING_RUNS: RunningNow[] = [];

const minutes = (n: number) => `${n} minute${n === 1 ? "" : "s"}`;
const sum = (all: number[]) => all.reduce((a, b) => a + b, 0);

/** The owner's share of what the customer pays for it so far, in the unit of the ledger. */
const share = (r: RunningNow, percent: number) => (r.own ? 0 : (Number(r.charged) * percent) / 100);

/**
 * What they have earned and the ledger does not have yet. One that it has booked in part counts
 * with the rest alone, and one that it has whole, or more of, with nothing.
 */
export function notBooked(running: RunningNow[], percent: number, builds: EarningBuild[]): number {
  const booked = new Map(builds.map((b) => [b.build_id, Number(b.amount)]));
  return sum(running.map((r) => Math.max(0, share(r, percent) - (booked.get(r.build_id) ?? 0))));
}

/** For the card of a machine: "In use now: a phone in the browser, for 3 minutes." */
export function inUse(running: RunningNow[]): string | undefined {
  if (running.length === 0) return undefined;
  const each = running.map((r) => {
    const what = r.phone ? "phone in the browser" : "build";
    const long = r.minutes > 0 ? `for ${minutes(r.minutes)}` : "which is just starting";
    return r.own ? `your own ${what}, ${long}, earns nothing` : `a ${what}, ${long}`;
  });
  return `In use now: ${listed(each)}.`;
}

/** While something goes off that its owner has switched off. */
export const stillOn = (n: number) =>
  n === 0
    ? "Nobody works on it now."
    : `${n} build${n === 1 ? " or phone is" : "s or phones are"} still on.`;

/** "Running now: 3 minutes, 1.275 GRID so far. It is booked every few minutes." */
export function runningNow(running: RunningNow[], percent?: number): string | undefined {
  if (running.length === 0) return undefined;
  const paid = running.filter((r) => !r.own);
  const own = running.length - paid.length;
  if (paid.length === 0) {
    return `Running now: ${minutes(sum(running.map((r) => r.minutes)))}. What you order yourself earns nothing on your own Mac.`;
  }
  const phones = paid.filter((r) => r.phone).length;
  const many = paid.length > 1;
  const [they, are] = many ? ["They", "are"] : ["It", "is"];
  const booked =
    phones === paid.length
      ? `${they} ${are} booked every few minutes.`
      : phones === 0
        ? many
          ? "Each is booked when it ends."
          : "It is booked when it ends."
        : "A phone is booked every few minutes, a build when it ends.";
  const total = sum(paid.map((r) => r.minutes));
  const parts = [
    many ? `${paid.length} orders` : "",
    `${minutes(total)}${many ? " together" : ""}`,
    percent === undefined ? "" : `${formatLedgerGrid(String(sum(paid.map((r) => share(r, percent)))))} so far`,
  ];
  return `Running now: ${parts.filter(Boolean).join(", ")}. ${booked}${own > 0 ? " What you order yourself is not counted." : ""}`;
}
