import { browserApi } from "@/lib/api";
import type { EarningBuild, EarningBuildsPage } from "@/lib/types";

const BUILDS = "/api/v1/provide/earnings/builds";

/** The newest builds and phones of the owner, at least all that ended after `since`. */
export async function buildsSince(since: number): Promise<EarningBuild[]> {
  const found = new Map<string, EarningBuild>();
  let before = "";
  for (;;) {
    const page = await browserApi().get<EarningBuildsPage>(
      before ? `${BUILDS}?before=${encodeURIComponent(before)}` : BUILDS,
    );
    for (const b of page.builds) found.set(b.build_id, b);
    const oldest = page.builds.at(-1);
    if (!page.more || !oldest || Date.parse(oldest.closed_at) < since) {
      return [...found.values()];
    }
    before = oldest.build_id;
  }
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
