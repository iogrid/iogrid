"use client";

import { read, useLook } from "@/lib/look";
import { ago, count, when } from "@/lib/words";

import { dayName } from "../people/requests";
import { type Account, type Connection, kindName, NEVER, whose, type WorkOrder } from "./data";

/** One thing that was done about a report. */
export type MisuseStep = { at: string; who: string | null; what: string; note: string; machine?: string; customer?: string };

/** Somebody has told us that ioGrid was misused. identity-svc has the register. A list has no words of anybody. */
export type Misuse = {
  id: string;
  /** A day, without a time. */
  arrived_on: string;
  happened_at: string;
  /** The exit that they saw. */
  address?: string;
  port?: number;
  order?: string;
  /** Who told us. Missing when nobody knows it, and when it is forgotten. */
  mail?: string;
  says?: string;
  noted_at: string;
  ended_at?: string;
  ended_how?: "answered" | "nothing";
  did: string[];
  steps?: MisuseStep[];
};

export type ExitComputer = {
  provider_id: string;
  address: string;
  /** Missing: it had it already when we began to write addresses down. */
  since?: string;
  until?: string;
  last_seen: string;
  removed: boolean;
  connections: Connection[];
  orders: WorkOrder[];
  more: boolean;
};

/** Which computers had the exit from an hour before to an hour after, and who used them then. */
export type Exit = { from: string; to: string; forgotten: boolean; computers: ExitComputer[]; more: boolean; /** Whoever had a proxy connection can be missing. */ proxy_unsure?: boolean; order?: WorkOrder };

export const MISUSE = "/api/v1/admin/misuse";
export const pathOfMisuse = (id: string) => `${MISUSE}/${encodeURIComponent(id)}`;
export const pageOfMisuse = (id: string) => `/network/misuse/${encodeURIComponent(id)}`;

/** Those without a decision, the oldest on top. They name people, so each look is written down. */
export const useOpenMisuse = (every = NEVER) => useLook(() => read<{ reports: Misuse[] }>(`${MISUSE}?open=yes`), every);

const day = (iso: string) => dayName(iso.slice(0, 10));
/** The day itself, not its first minute: a report that came today is not "9 hours ago". */
function age(arrived: string, now: number): string {
  const days = Math.floor((now - Date.parse(`${arrived}T00:00:00Z`)) / 86_400_000);
  return days < 1 ? "today" : ago(now - days * 86_400_000, now);
}

/** "2 reports of misuse are open, the first came 3 days ago", for whoever looks at the day. */
export function openWords(open: Misuse[], now = Date.now()): string {
  const first = open.map((r) => r.arrived_on).sort()[0];
  return first ? `${count(open.length, "report is", "reports are")} open, ${open.length === 1 ? "it" : "the first"} came ${age(first, now)}` : "No report is open";
}

/** How a report stands, in one or two sentences. */
export function standingOf(r: Misuse): string {
  const stopped = [r.did.includes("computer") && "a computer", r.did.some((d) => d === "customer" || d === "vpn") && "a customer"].filter(Boolean).join(" and ");
  const did = stopped ? `We stopped ${stopped}. ` : "";
  if (!r.ended_at) return `${did}It is open.`;
  return `${did}${r.ended_how === "answered" ? "Answered" : "Ended"} on ${day(r.ended_at)}${r.ended_how === "nothing" && !stopped ? ": nothing had to be done" : ""}.`;
}

export const nameOfReport = (r: Misuse) => (r.mail ? `From ${r.mail}` : `Report of ${dayName(r.arrived_on)}`);

const STEPS: Record<string, string> = {
  came: "Written down",
  computer: "Stopped a computer",
  customer: "Stopped the balance of a customer",
  vpn: "Stopped the VPN of a customer",
  answered: "Answered",
  nothing: "Ended: nothing more had to be done",
  forgotten: "Forgot who told us",
};
export const stepOf = (s: MisuseStep) => STEPS[s.what] ?? s.what;

type Used = { what: string; times: number; first: string; last?: string; open: boolean };
/** Somebody who used a computer at that time, whatever for. */
export type User = {
  key: string;
  /** A person, a workspace, or the number of a phone. Missing when it is forgotten who that was. */
  customer?: string;
  account?: Account;
  /** Their balances. Empty for a phone without an account. */
  workspaces: string[];
  /** Who has ordered something there, as far as an order says it, and is not the person of the account. */
  others: string[];
  used: Used[];
};

/** The VPN names a customer by the account and everything else by the workspace: here one person is one user. */
export function usersOf(c: Pick<ExitComputer, "connections" | "orders">, accounts?: Account[]): User[] {
  const users = new Map<string, User>();
  const add = (what: string, customer: string | undefined, isWorkspace: boolean, began: string, ended: string | undefined, open: boolean, by?: string) => {
    const account = customer ? whose(accounts, customer) : undefined;
    const key = account?.user ?? customer ?? "forgotten";
    const user = users.get(key) ?? { key, customer, account, workspaces: isWorkspace ? [customer!] : (account?.workspaces ?? []), others: [], used: [] };
    users.set(key, user);
    if (isWorkspace && !user.workspaces.includes(customer!)) user.workspaces = [...user.workspaces, customer!];
    if (by && by !== account?.user && !user.others.includes(by)) user.others = [...user.others, by];
    const so = user.used.find((u) => u.what === what);
    if (!so) return void user.used.push({ what, times: 1, first: began, last: ended, open });
    so.times++;
    so.open ||= open;
    if (Date.parse(began) < Date.parse(so.first)) so.first = began;
    if (ended && !(Date.parse(so.last ?? "") >= Date.parse(ended))) so.last = ended;
  };
  for (const v of c.connections) add("vpn", v.customer, false, v.began, v.ended, v.open);
  // Of a proxy connection that nobody saw begin, nobody saw the end either, so it is not said to be open.
  for (const o of c.orders) add(o.kind, o.customer, true, o.began ?? o.ordered, o.ended, !o.ended && (o.kind !== "bandwidth" || o.began !== undefined), o.person);
  return [...users.values()];
}

const NAMES: Record<string, string> = { vpn: "VPN connection", bandwidth: "proxy connection" };

/** "2 VPN connections, 30 Dec 2026, 21:02 to 30 Dec 2026, 21:40". */
export function usedWords({ what, times, first, last, open }: Used): string {
  const until = open ? ", still open" : last ? ` to ${when(last)}` : "";
  return `${count(times, NAMES[what] ?? kindName(what))}, ${times > 1 && !last && !open ? "the first " : ""}${when(first)}${until}`;
}

/**
 * What the exit says about who it was, and what it does not. `users`: everybody on all of these computers at that time;
 * whoever is forgotten counts as one, for nobody knows how many they are.
 */
export function canSay({ forgotten, computers, more, proxy_unsure }: Exit, users: User[]): string[] {
  if (!computers.length)
    return [
      forgotten
        ? "This is longer ago than a month. Which computer had an address, and who used it, is forgotten by then."
        : "No computer of ioGrid had this address at that time, as far as it is written down. Then it was somebody else.",
    ];
  const known = users.filter((u) => u.customer).length, lost = users.length > known, cut = computers.some((c) => c.more);
  return [
    ...(computers.length > 1 || more ? ["More than one computer had this address. A home has one address for all of its computers, so nobody can say which one it was."] : []),
    lost || forgotten
      ? "This is a month ago or longer, and whose a connection was is forgotten by then."
      : known > 1 || cut || (known && proxy_unsure)
        ? `${cut || proxy_unsure ? "At least " : ""}${count(known, "customer")} used it at that time. Nobody can say which of them it was.`
        : known === 1
          ? "Only one customer used it at that time. That points at them and proves nothing."
          : proxy_unsure
            ? "No customer is written down for that time."
            : "No customer used it at that time.",
    ...(proxy_unsure && !lost && !forgotten ? ["For all or a part of that time we did not write down yet when a proxy connection ended, so somebody who had one for more than an hour can be missing here."] : []),
    "At a home, whoever lives there goes out by the same address too, without ioGrid. We do not keep what anybody visits, nor which connection had which port.",
  ];
}
