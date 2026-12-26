import { ApiError } from "@/lib/api";
import { protoTimestampToMillis } from "@/lib/format";
import { isMac, machineName, machineNow, type MacState } from "@/lib/machine";
import type { Phones } from "@/lib/phones";
import type {
  CustomerBalance,
  CustomerCredit,
  GetCurrentStateResponse,
  OwnerEarnings,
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

export interface HomeMac {
  id: string;
  name: string;
  mac: boolean;
  /** "works": something of somebody runs on it now. */
  state: MacState | "works";
  /** When it was heard of the last time. */
  seen?: string;
  /** Why it is so, where the word alone does not say it. */
  why?: string;
  /** What runs on it now. */
  now: RunningNow[];
}

export interface HomeAnswer {
  as_of: string;
  missing: Missing;
  /** `now`: with the minutes of what runs now. Null: only the books have answered. */
  balance: { books: CustomerBalance; now: CustomerCredit | null } | null;
  earnings: OwnerEarnings | null;
  macs: HomeMac[] | null;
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
async function macs(ask: Ask): Promise<HomeMac[]> {
  const dash = await ask<ProviderDashboard>(DASHBOARD);
  if (typeof dash?.has_provider !== "boolean" && !Array.isArray(dash?.providers)) throw new Error("not a dashboard");
  return Promise.all(
    (dash.providers ?? []).map(async (p, i) => {
      const id = p.id?.value ?? "";
      const state = i === 0 ? dash.state : await ask<ProviderDashboard>(`${DASHBOARD}?provider_id=${encodeURIComponent(id)}`).then((one) => one.state, () => null);
      return oneMac(p, state, dash);
    }),
  );
}

function oneMac(p: ProviderRef, state: GetCurrentStateResponse | null | undefined, dash: ProviderDashboard): HomeMac {
  const id = p.id?.value ?? "";
  const says = machineNow(p, state, Date.now(), dash.macs ? (dash.macs[id] ?? null) : undefined);
  const now = says.off ? [] : (dash.running ?? []).filter((r) => r.provider_id === id);
  const heard = protoTimestampToMillis(p.lastSeenAt);
  return {
    id,
    name: machineName(p).name,
    mac: isMac(p),
    state: now.length > 0 ? "works" : says.state,
    seen: heard === null ? undefined : new Date(heard).toISOString(),
    why: says.why,
    now,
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

/** `person`: whose earnings they shall be. Those of somebody else do not come. */
export async function homeOf(ask: Ask, workspace: string, person?: string): Promise<HomeAnswer> {
  const missing: Missing = {};
  const part = <T>(name: Part, ms: number, answer: Promise<T>): Promise<T | null> =>
    within(ms, answer).catch((e: unknown) => {
      missing[name] = wasRefused(e) ? "refused" : "silent";
      return null;
    });
  // Together: what goes from the earnings into the balance in between would be in both, or in none.
  const [has, earned, machines, all] = await Promise.all([
    part("balance", MONEY, balance(ask, workspace)),
    part("earnings", MONEY, ask<OwnerEarnings>(`/api/v1/provide/earnings${person ? `?person=${person}` : ""}`).then(rightEarnings)),
    part("macs", REST, macs(ask)),
    part("phones", REST, phones(ask, workspace)),
  ]);
  return { as_of: new Date().toISOString(), missing, balance: has, earnings: earned, macs: machines, phones: all };
}
