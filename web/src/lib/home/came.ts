import type { BalanceLine } from "@/lib/types";

/** So many lines of what was earned the server gives at most. */
const FULL = 50;

/**
 * What his computers have added to the balance in this month. The books have one line for a day, and their days
 * are those of UTC. Undefined: nothing, or older lines of this month are not in the list.
 */
export function addedThisMonth(lines: BalanceLine[], now = new Date()): bigint | undefined {
  const month = now.toISOString().slice(0, 7);
  const earned = lines.filter((l) => l.kind === "earned" && /^\d+$/.test(l.amount));
  if (earned.length >= FULL && earned.every((l) => l.at.startsWith(month))) return undefined;
  return earned.filter((l) => l.at.startsWith(month)).reduce((sum, l) => sum + BigInt(l.amount), 0n) || undefined;
}
