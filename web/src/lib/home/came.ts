import type { BalanceLine } from "@/lib/types";

/** So many lines of what was earned the server gives at most. */
const FULL = 50;

/**
 * What came into the balance from his computers, today and in this month. The books have one line for a day, and
 * their days are those of UTC. Undefined: nothing came, or older lines of this month are not in the list.
 */
export function cameIn(lines: BalanceLine[], now = new Date()): { today?: bigint; month?: bigint } {
  const day = now.toISOString().slice(0, 10);
  const earned = lines.filter((l) => l.kind === "earned" && /^\d+$/.test(l.amount));
  const sum = (start: string) => earned.filter((l) => l.at.startsWith(start)).reduce((all, l) => all + BigInt(l.amount), 0n) || undefined;
  const whole = earned.length < FULL || earned.some((l) => l.at.slice(0, 7) < day.slice(0, 7));
  return { today: sum(day), month: whole ? sum(day.slice(0, 7)) : undefined };
}
