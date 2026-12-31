import { ApiError } from "@/lib/api";
import { protoTimestampToMillis } from "@/lib/format";
import { doesPhones, isMac, isOlder, machineName, machineNow, onlyOf, phonesAlone, sharesConnection, traffic, type MachineNow, type MacState } from "@/lib/machine";
import type { Phones } from "@/lib/phones";
import type {
  CustomerBalance,
  CustomerCredit,
  GetCurrentStateResponse,
  MachineProgram,
  OwnerEarnings,
  OwnerTerms,
  ProviderDashboard,
  ProviderRef,
  RunningNow,
} from "@/lib/types";

/**
 * All that somebody has here, in one answer: his balance, what his Macs earn, his Macs and his phones. It is
 * put together at the server of the website from calls that are there (a view composed at the edge). Each part
 * may fail alone: then it is null, and `missing` says so. So nobody sees a sum of which a part is not there.
 */

export type Part = "balance" | "earnings" | "macs" | "phones";
/** "refused": not for whoever asks, so what was known before is not for him either. */
export type Missing = Partial<Record<Part, "refused" | "silent">>;

/** One machine: what it is, what it does now, and why. */
export interface HomeMac extends Omit<MachineNow, "state"> {
  id: string;
  name: string;
  mac: boolean;
  /** "works": something of somebody runs on it now. */
  state: MacState | "works";
  /** When it was heard of the last time. */
  seen?: string;
  /** What runs on it now. */
  now: RunningNow[];
  about: MacFacts;
}

/** The rest of it, for its own page. */
export interface MacFacts {
  /** The name that its network gave it, where its owner would not know it by that. */
  technical?: string;
  system?: string;
  chip?: string;
  /** For its drawing only. */
  model?: string;
  processors?: number;
  /** In GB. */
  memory?: number;
  /** Of the ioGrid program. */
  version?: string;
  added?: string;
  /** What it may do for others. */
  does: { iphone: boolean; android: boolean; connection: boolean };
  /** The kinds of work that it was added for, see onlyOf() in lib/machine.ts. Undefined: there is no limit. */
  only?: string[];
  /** It hears what its owner switches off here. */
  hears: boolean;
  /** See phonesAlone() in lib/machine.ts. */
  phonesAlone?: "today" | "newer";
  /** Its program is from before the switches. */
  older: boolean;
  /** In percent. */
  load?: { processors: number; memory: number };
  /** Bytes in this month. */
  traffic: number;
  /** Whether ioGrid has looked at it. Undefined: that is not known. */
  check?: { checked?: boolean; askedAt?: string | null; answeredAt?: string | null; reason?: string };
  /** Undefined: that is not known. */
  program?: MachineProgram;
}

export interface HomeAnswer {
  as_of: string;
  missing: Missing;
  /** `now`: with the minutes of what runs now. Null: only the books have answered. */
  balance: { books: CustomerBalance; now: CustomerCredit | null } | null;
  earnings: OwnerEarnings | null;
  macs: HomeMac[] | null;
  /** What this person has answered to the terms for owners. Null: that is not known. */
  terms: OwnerTerms | null;
  phones: Phones | null;
}

/** One call that is there today, as whoever is signed in. It throws an ApiError when it is refused. */
export type Ask = <T>(path: string) => Promise<T>;

/** So long a part may take, in milliseconds. The money is worth waiting for a little longer. */
const MONEY = 8_000;
const REST = 5_000;

/** Less than nothing is possible: a payment was given back after its tokens were used. */
const AMOUNT = /^-?\d+$/;
export const WHOLE = /^\d+$/;

/** An answer that is not a balance is a mistake to show, never "0 GRID". */
function rightBooks(b: CustomerBalance): CustomerBalance {
  if (!AMOUNT.test(b?.available) || !WHOLE.test(b.reserved) || !Array.isArray(b.lines)) throw new Error("not a balance");
  return b;
}

function rightEarnings(e: OwnerEarnings): OwnerEarnings {
  const sums = [e?.waiting, e?.payable, e?.held, e?.in_payout, e?.paid].map((sum) => sum?.amount);
  if (!sums.every((amount) => WHOLE.test(amount)) || !WHOLE.test(e.in_balance ?? "0") || typeof e.earned?.builds !== "number") {
    throw new Error("not earnings");
  }
  return e;
}

/** What the lines of the books come to, for each of the two. */
const booked = (b: CustomerBalance | CustomerCredit) => BigInt(b.available) + BigInt(b.reserved);

async function balance(ask: Ask, workspace: string, once = false): Promise<NonNullable<HomeAnswer["balance"]>> {
  const [books, now] = await Promise.all([
    ask<CustomerBalance>(`/api/v1/customer/billing/balance?workspace_id=${workspace}`).then(rightBooks),
    ask<CustomerCredit>(`/api/v1/customer/credit?workspace_id=${workspace}`).catch(() => null),
  ]);
  if (!now || !AMOUNT.test(now.balance) || !AMOUNT.test(now.available)) return { books, now: null };
  // Something was booked between the two answers: a phone would have two lines, or none.
  if (!once && WHOLE.test(now.reserved) && booked(books) !== booked(now)) return balance(ask, workspace, true);
  return { books, now };
}

const DASHBOARD = "/api/v1/provide/dashboard";

/** The dashboard has the state of the first machine; each other one is asked for. */
async function macs(ask: Ask): Promise<{ list: HomeMac[]; terms: OwnerTerms | null }> {
  const dash = await ask<ProviderDashboard>(DASHBOARD);
  if (typeof dash?.has_provider !== "boolean" && !Array.isArray(dash?.providers)) throw new Error("not a dashboard");
  const list = await Promise.all(
    (dash.providers ?? []).map(async (p, i) => {
      const id = p.id?.value ?? "";
      const state = i === 0 ? dash.state : await ask<ProviderDashboard>(`${DASHBOARD}?provider_id=${encodeURIComponent(id)}`).then((one) => one.state, () => null);
      return oneMac(p, state, dash);
    }),
  );
  const terms = dash.terms;
  return { list, terms: typeof terms?.accepted === "string" && typeof terms.answered === "string" ? terms : null };
}

function oneMac(p: ProviderRef, state: GetCurrentStateResponse | null | undefined, dash: ProviderDashboard): HomeMac {
  const id = p.id?.value ?? "";
  const says = dash.macs ? (dash.macs[id] ?? null) : undefined;
  const program = dash.programs?.[id];
  const is = machineNow(p, state, Date.now(), says, program);
  const now = is.state === "silent" ? [] : (dash.running ?? []).filter((r) => r.provider_id === id);
  const heard = protoTimestampToMillis(p.lastSeenAt);
  const { name, technical } = machineName(p);
  const host = p.hostInfo;
  const usage = is.state === "silent" ? undefined : state?.usage;
  return {
    ...is,
    id,
    name,
    mac: isMac(p),
    // A pause, and a stop of ioGrid, stand above what still runs there until its end.
    state: now.length > 0 && is.state !== "paused" && is.state !== "stopped" ? "works" : is.state,
    seen: heard === null ? undefined : new Date(heard).toISOString(),
    now,
    about: {
      technical,
      system: host?.osVersion || undefined,
      chip: host?.cpuModel || undefined,
      model: host?.model || undefined,
      processors: host?.cpuLogicalCores || undefined,
      memory: Math.round(Number(host?.totalMemoryMib ?? 0) / 1024) || undefined,
      version: host?.daemonVersion || undefined,
      added: p.registeredAt ?? undefined,
      does: { ...doesPhones(p), connection: sharesConnection(p, state) },
      only: onlyOf(p),
      hears: !!says?.hears,
      phonesAlone: phonesAlone(p),
      older: isOlder(p),
      load: usage && { processors: usage.cpuPercent ?? 0, memory: usage.memoryPercent ?? 0 },
      traffic: traffic(state),
      check: p.buildCheck ?? undefined,
      program,
    },
  };
}

async function phones(ask: Ask, workspace: string): Promise<Phones> {
  const all = await ask<Phones>(`/api/v1/customer/phones?workspace_id=${workspace}`);
  if (!Array.isArray(all?.phones)) throw new Error("not a list");
  return all;
}

function within<T>(ms: number, answer: Promise<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error("no answer in time")), ms);
    answer.then(resolve, reject).finally(() => clearTimeout(timer));
  });
}

const wasRefused = (e: unknown) => e instanceof ApiError && [401, 403, 404].includes(e.status);

/**
 * `person`: whose earnings they shall be. Those of somebody else do not come. `workspace`: empty when his
 * workspaces do not answer. His Macs and what they earned belong to the person, so they come all the same.
 */
export async function homeOf(ask: Ask, workspace: string, person?: string): Promise<HomeAnswer> {
  const missing: Missing = {};
  const part = <T>(name: Part, ms: number, answer: Promise<T>): Promise<T | null> =>
    within(ms, answer).catch((e: unknown) => {
      missing[name] = wasRefused(e) ? "refused" : "silent";
      return null;
    });
  const inIt = <T>(call: () => Promise<T>) => (workspace ? call() : Promise.reject<T>(new Error("no workspace")));
  // Together: what goes from the earnings into the balance in between would be in both, or in none.
  const [has, earned, machines, all] = await Promise.all([
    part("balance", MONEY, inIt(() => balance(ask, workspace))),
    part("earnings", MONEY, ask<OwnerEarnings>(`/api/v1/provide/earnings${person ? `?person=${person}` : ""}`).then(rightEarnings)),
    part("macs", REST, macs(ask)),
    part("phones", REST, inIt(() => phones(ask, workspace))),
  ]);
  return { as_of: new Date().toISOString(), missing, balance: has, earnings: earned, macs: machines?.list ?? null, terms: machines?.terms ?? null, phones: all };
}
