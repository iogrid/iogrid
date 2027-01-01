"use client";

import * as React from "react";
import { useSearchParams } from "next/navigation";

import { ApiError, browserApi } from "@/lib/api";
import { inTime } from "@/lib/in-time";
import type { BalanceLine } from "@/lib/types";
import { UUID } from "@/lib/uuid";
import type { Shown } from "@/lib/wallet";

export type State =
  | "waiting"
  | "checking"
  | "added"
  | "taken_back"
  | "expired"
  | "given_up"
  | "help"
  | "closed";

/** One purchase of tokens, as our own service tells it. */
export type TopUp = {
  id: string;
  units: number;
  amount: string;
  /** Of the whole purchase, in the smallest unit of the currency. */
  price: number;
  currency: string;
  state: State;
  /** What of it is in the balance now, and what was once and went back to the buyer. */
  added: string;
  taken_back: string;
  wrong?: boolean;
  late?: boolean;
  twice?: boolean;
  test?: boolean;
  /** Only while somebody can pay it. */
  pay_at?: string;
  /** Where he reads the receipt of a payment that has arrived, on the page of Ping. */
  receipt?: string;
  expires_at?: string;
  created_at: string;
};

export type Shop = {
  sells: boolean;
  /** Something is wrong with our connection to Ping: tokens are sold here, but not right now. */
  broken: boolean;
  unit: string;
  unit_price: number;
  currency: string;
  /** How many minutes of an iPhone build one unit pays for. */
  unit_minutes: number;
  min_units: number;
  max_units: number;
  /** What the page of Ping calls this balance, so that a buyer can compare the two. */
  label: string;
  /** These payments are only a test: nobody is charged. */
  test: boolean;
  /** What a month of the VPN costs, in the smallest unit of GRID. Only when one is sold, and to whoever may buy. */
  vpn_month?: string;
  /** The newest first. */
  topups: TopUp[];
};

export const PATH = "/api/v1/customer/billing/topups";

/** Whether something can still happen to a purchase by itself. */
export const onItsWay = (t: TopUp) => t.state === "waiting" || t.state === "checking";

/**
 * The time to pay it is over. Our service says so a moment later than the clock does. An order that still has
 * time but no address to pay it at is not over: it can be paid again once Ping answers us.
 */
export const isOver = (t: TopUp) =>
  t.state === "expired" || (t.state === "waiting" && !t.pay_at && !(Date.parse(t.expires_at ?? "") > Date.now()));

/** For so long an order that was not paid in time is spoken of by itself; then it is among those without a payment. */
const DAY = 86_400_000;
const isRecent = (t: TopUp) => Date.now() < Date.parse(t.expires_at ?? t.created_at) + DAY;

/** What has come in for a purchase, and gone out again. The balance keeps for which ones it was read. */
export const cameIn = (t: TopUp) => `${t.id} ${t.added} ${t.taken_back}`;

/** What the lines of the balance come to for a purchase. Undefined: there is none. */
export function booked({ id }: TopUp, lines: BalanceLine[] = []): bigint | undefined {
  const own = lines.filter((l) => l.topup === id);
  return own.length ? own.reduce((sum, l) => sum + BigInt(l.amount), 0n) : undefined;
}

/** The payments of a purchase that the lines of the balance tell of, the first one first. Each has its own line. */
const payments = ({ id }: TopUp, lines: BalanceLine[] = []) =>
  lines.filter((l) => l.kind === "topup" && l.topup === id && BigInt(l.amount) > 0n).reverse();
const sumOf = (lines: BalanceLine[]) => lines.reduce((sum, l) => sum + BigInt(l.amount), 0n);

/** All that has ever come in for a purchase, also what went back to the buyer after that. */
const everIn = (t: TopUp) => BigInt(t.added) + BigInt(t.taken_back);

/** The balance knows of a payment, the first one or one more, that the list of the orders does not know yet. */
export const isAhead = (t: TopUp, lines?: BalanceLine[]) =>
  t.state !== "help" && t.state !== "closed" && sumOf(payments(t, lines)) > everIn(t);

/**
 * What somebody has bought and paid with one order, all payments of it together. Our service says only that there
 * was more than one. Each of them is the whole price for the whole amount, so their number is known where the sum
 * and the lines of the balance agree on it. Where they do not (one of us has booked another amount by hand),
 * neither number nor price is said. An order that is not paid yet is what it asks for.
 */
export function paidFor(t: TopUp, lines?: BalanceLine[]): { grid: string; price?: number; times: number; at: string[] } {
  const own = payments(t, lines);
  const one = BigInt(t.amount);
  const sum = everIn(t) || one;
  const whole = sum % one === 0n && own.every((l) => BigInt(l.amount) === one);
  const times = Number(sum / one);
  if (!t.twice) return { grid: String(sum), price: whole && times === 1 ? t.price : undefined, times: 1, at: own.slice(-1).map((l) => l.at) };
  const all = sumOf(own) === sum; // the oldest lines of a long list are not there
  return { grid: String(sum), price: whole && times > 1 ? t.price * times : undefined, times, at: all ? own.map((l) => l.at) : [] };
}

/** So many lines the balance has at most. */
const LINES = 50;
/** Whether the lines reach back to a purchase, so that it has one as soon as it is in the balance. */
const reach = (lines: BalanceLine[], { created_at: at }: TopUp) => lines.length < LINES || Date.parse(at) > Date.parse(lines.at(-1)!.at);

/**
 * A purchase beside the balance. The two are two answers, and either can be the newer one: the one that
 * knows first of a payment takes the other along. So nobody sees his new balance beside an order that still
 * asks for its money, nor an order that is added beside the balance of before, nor the GRID of one payment beside
 * the balance after two.
 */
export function beside(t: TopUp, balance: Shown | null, failed: boolean): TopUp {
  const lines = balance?.books.lines;
  const sum = booked(t, lines);
  if (isAhead(t, lines)) {
    const own = payments(t, lines);
    const added = String(sumOf(own) - BigInt(t.taken_back));
    return { ...t, state: "added", added, twice: t.twice || own.length > 1 };
  }
  // That balance was read for the orders as they were before, or before they were here. The next one is on its way.
  const before = balance && reach(balance.books.lines, t) && !balance.moved.split(",").includes(cameIn(t));
  return t.state === "added" && sum === undefined && before && !failed ? { ...t, state: "checking" } : t;
}

const something = (shop: Shop) => shop.sells || shop.broken || shop.topups.length > 0;

/**
 * Gives up an order, so that nobody pays it by mistake. False: that is no longer possible, for
 * somebody is just paying it or has paid it. Money that comes in after all still counts.
 */
export async function giveUp(workspace: string, id: string): Promise<boolean> {
  const answer = await browserApi().post<{ canceled: boolean }>(`${PATH}/${id}/cancel`, { workspace_id: workspace });
  return answer.canceled;
}

/** How often we look in the first minute after a buyer has come back. */
const SOON = 4_000;
const LOOKS_SOON = 15;
/** And later, while somebody sees the page, and while nobody does. */
const SEEN = 20_000;
const UNSEEN = 60_000;

/**
 * Whether this browser has seen that tokens are sold to a workspace. Somebody who has not is
 * told nothing about it while our service gives no answer, for perhaps nothing is sold here.
 */
const seen = {
  key: (workspace: string) => `iogrid.buys-tokens.${workspace}`,
  read(workspace: string) {
    try {
      return window.localStorage.getItem(this.key(workspace)) !== null;
    } catch {
      return true; // this browser keeps nothing: better one line too many than a payment that nobody explains
    }
  },
  write(workspace: string, yes: boolean) {
    try {
      if (yes) window.localStorage.setItem(this.key(workspace), "1");
      else window.localStorage.removeItem(this.key(workspace));
    } catch {
      // as above
    }
  },
};

/** The orders whose time was over and that somebody has closed in this browser. */
const closed = {
  key: "iogrid.closed-orders",
  most: 50,
  read(): string[] {
    try {
      const ids: unknown = JSON.parse(window.localStorage.getItem(this.key) ?? "[]");
      return Array.isArray(ids) ? ids.filter((id) => typeof id === "string") : [];
    } catch {
      return []; // as above; then an order is closed until the page is loaded again
    }
  },
  add(id: string) {
    const ids = [id, ...this.read().filter((other) => other !== id)].slice(0, this.most);
    try {
      window.localStorage.setItem(this.key, JSON.stringify(ids));
    } catch {
      // as above
    }
    return ids;
  },
};

const NONE: ReadonlySet<string> = new Set();

/**
 * What our own service says about buying tokens, and again while a payment is on its way.
 *
 * The address of the page only says which purchase its buyer has come back from
 * (`topup=<id>`). It says nothing about the result, and nothing here believes that it does:
 * our service reads that payment itself, and tells it only about a purchase of this
 * workspace. An id of somebody else, or an invented one, finds nothing.
 *
 * Somebody can pay in another tab, too, or on his phone. So our service reads the payment of each open
 * order once when this page is loaded and when it is in front again. `sure` are those for which it has
 * answered: of the others the page does not know that nobody has paid.
 *
 * An order can be paid when its time is over, too: Ping takes such a payment a little later, and tells our service.
 * So the page goes on asking about an order whose time has run out, for a day at most, and speaks of it until
 * somebody closes it.
 * `over` are those of which it has spoken: what becomes of them is news.
 */
export function useShop(workspace: string) {
  const named = useSearchParams()?.get("topup") ?? "";
  const back = UUID.test(named) ? named.toLowerCase() : "";
  const [shop, setShop] = React.useState<Shop | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [sure, setSure] = React.useState(NONE);
  const [over, setOver] = React.useState(NONE);
  const spoken = React.useRef(NONE);
  const [shut, setShut] = React.useState(() => closed.read());
  const close = React.useCallback((id: string) => setShut((ids) => [...ids, ...closed.add(id)]), []);
  const open = React.useRef<string[]>([]);
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    let gone = false;
    let looks = 0;
    let wait = SOON;
    const follows = open.current[0] ?? back; // read again and again in the first minute
    let read = follows; // the payment that our service shall read
    const done = new Set<string>();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async (): Promise<void> => {
      let more = true;
      try {
        const now = await inTime(
          browserApi().get<Shop>(`${PATH}?workspace_id=${workspace}${read && `&returned=${read}`}`),
        );
        if (gone) return;
        const looked = document.visibilityState === "visible";
        if (read) done.add(read);
        const run = now.topups.filter((t) => isOver(t) && (t.id === back || isRecent(t)) && !spoken.current.has(t.id));
        if (run.length) spoken.current = new Set([...spoken.current, ...run.map((t) => t.id)]);
        setShop(now);
        setOver(spoken.current);
        setFailed(false);
        setSure(looked ? new Set(done) : NONE);
        open.current = now.topups.filter((t) => t.state === "waiting").map((t) => t.id);
        seen.write(workspace, something(now));
        const next = looked && open.current.find((id) => !done.has(id));
        if (next) {
          read = next;
          return look();
        }
        read = now.topups.some((t) => t.id === follows && onItsWay(t)) ? follows : "";
        const no = closed.read();
        more = now.topups.some(
          (t) => onItsWay(t) || (isOver(t) && isRecent(t) && spoken.current.has(t.id) && !no.includes(t.id)),
        );
      } catch (e) {
        if (gone) return;
        setSure(NONE);
        done.clear();
        // 404: there is nothing to buy here, not even a question about it. But the way to pay an order that
        // stood here is shut now, and opens only with an answer.
        const none = e instanceof ApiError && e.status === 404;
        more = !none || open.current.length > 0;
        if (none) wait = SEEN;
        setFailed(more && seen.read(workspace));
      }
      looks++;
      if (!read || looks > LOOKS_SOON) wait = Math.min(wait * 1.3, document.visibilityState === "visible" ? SEEN : UNSEEN);
      if (more) timer = setTimeout(look, wait);
    };
    void look();
    const turned = () => {
      setSure(NONE);
      if (document.visibilityState === "visible") again();
    };
    // The browser has kept this page while he was on the page of Ping, and shows it as it was.
    const kept = (e: PageTransitionEvent) => e.persisted && turned();
    document.addEventListener("visibilitychange", turned);
    window.addEventListener("pageshow", kept);
    return () => {
      gone = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", turned);
      window.removeEventListener("pageshow", kept);
    };
  }, [workspace, back, asked]);
  return { shop, back, failed, sure, over, shut, close, again };
}

const NAMES: Record<State, string> = {
  waiting: "Not paid yet",
  checking: "On its way to you",
  added: "In your balance",
  taken_back: "Taken back",
  expired: "Not paid in time",
  given_up: "Cancelled",
  help: "We look at it",
  closed: "Closed",
};

export const nameOf = (t: TopUp) => NAMES[t.state] ?? NAMES.help;

/** Somebody still has to do something about it: its buyer, Ping or one of us. */
export const isOpen = (t: TopUp) => onItsWay(t) || nameOf(t) === NAMES.help;
