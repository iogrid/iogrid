import { isMac, machineName, machineNow } from "@/lib/machine";
import { formatSince, protoTimestampToMillis } from "@/lib/format";
import type { EarningBuild, GetCurrentStateResponse, ProviderDashboard, ProviderRef, RunningNow } from "@/lib/types";

/** Stands on the page always. */
export const WHEN_YOU_EARN = "You earn when somebody else's phone or build runs on a Mac of this account.";

export interface WhyNothing {
  why: string;
  /** The next step is another machine. */
  add?: boolean;
}

/**
 * Why an owner has earned nothing today, and what he does next: the first reason that is true.
 * `today` is what the ledger has of today, and `running` what runs now.
 */
export function whyNothing(
  providers: ProviderRef[],
  states: Record<string, GetCurrentStateResponse | null | undefined>,
  macs: ProviderDashboard["macs"],
  today: EarningBuild[],
  running: RunningNow[],
  nowMs = Date.now(),
): WhyNothing | undefined {
  if (providers.length === 0) return undefined;
  const all = providers.map((p) => {
    const id = p.id?.value ?? "";
    return { p, now: machineNow(p, states[id], nowMs, macs ? (macs[id] ?? null) : undefined) };
  });
  const on = all.filter(({ now }) => !now.off);
  const mac = providers.every(isMac) ? "Mac" : "machine";

  if (on.length === 0) {
    const seen = providers.map((p) => protoTimestampToMillis(p.lastSeenAt) ?? 0);
    const last = Math.max(...seen);
    const since = last > 0 ? `since ${formatSince(last, nowMs)}` : "yet";
    const add = `add the ${mac} that you use now`;
    return providers.length === 1
      ? { why: `${called(providers[0])} has not been seen ${since}, so it earns nothing. Start it, or ${add}.`, add: true }
      : { why: `None of your ${mac}s has been seen ${since}, so they earn nothing. Start one, or ${add}.`, add: true };
  }

  const ready = on.filter(({ now }) => now.ready);
  if (ready.length === 0) {
    const { p, now } = on[0];
    const runs = `${called(p)} runs, but earns nothing now.`;
    if (now.label === "Ready for public builds") return { why: `${runs} ${waitsForCheck(p)}` };
    const next = now.switchOn ? "The command that switches it on stands below." : now.next;
    return { why: [runs, now.why, next].filter(Boolean).join(" "), add: now.other };
  }

  const own = [...today.map((b) => b.state === "own"), ...running.map((r) => r.own)];
  if (own.length > 0) {
    return {
      why: own.every(Boolean)
        ? "Your own phones and builds on your own Mac cost nothing and earn nothing."
        : "What ran today earned nothing. The list below says why.",
    };
  }
  return {
    why: ready.length === 1
      ? "Your Mac is ready. You earn when a customer uses it."
      : "Your Macs are ready. You earn when a customer uses one.",
  };
}

/** "Your Mac Desk", and "Your Mac with M4" for one whose name says nothing. */
function called(p: ProviderRef): string {
  const { name, technical } = machineName(p);
  if (technical || !p.displayName?.trim()) return name.startsWith("Your ") ? name : `Your ${name}`;
  return `Your ${isMac(p) ? "Mac" : "machine"} ${name}`;
}

function waitsForCheck({ buildCheck: check }: ProviderRef): string {
  const waits = "It gets phones and private apps only after ioGrid has checked it.";
  if (check?.answeredAt) return `${waits} ioGrid has said no: the reason stands below.`;
  return check?.askedAt ? `${waits} You have asked: the answer comes here within a day.` : `${waits} Ask for the check below.`;
}
