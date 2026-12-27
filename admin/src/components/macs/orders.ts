import { count, when } from "@/lib/words";

import type { Order, Program, Way } from "./macs";

/** How the owners get a version. */
export const WAYS: Record<Way, string> = {
  offer: "The owner is told, and decides",
  self: "By itself, when nobody uses it",
  must: "It must have it, from a time on",
};

export const machines = (n: number) => count(n, "machine");

/** How far a machine is, in the words of `providers-svc versions`. */
export function howFar(m: Program): string {
  const state =
    m.state === "old" ? "needs the command once" : m.state === "waiting" ? `waits for ${m.customers}` : m.state;
  return [
    m.state === "current" && m.wanted ? "has not heard it yet" : m.state === "current" ? "up to date" : state,
    m.pressed && "owner said yes",
    m.always && "always by itself",
    m.refused && "gets no orders",
    m.silent && `not there since ${when(m.seen_at)}`,
  ]
    .filter(Boolean)
    .join(", ");
}

/** "20 % of the Macs and 2 machines by name" */
export function forWhom({ share, machines: names, every_system }: Order): string {
  const named = names?.length ?? 0;
  const all = [share > 0 && `${share} % of ${every_system ? "all machines" : "the Macs"}`, named > 0 && `${machines(named)} by name`];
  return all.filter(Boolean).join(" and ") || "nobody: stopped";
}
