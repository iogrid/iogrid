"use client";

import * as React from "react";
import { useSearchParams } from "next/navigation";

import { ApiError, browserApi } from "@/lib/api";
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
  /** The newest first. */
  topups: TopUp[];
};

export const PATH = "/api/v1/customer/billing/topups";

/** Whether something can still happen to a purchase by itself. */
export const onItsWay = (t: TopUp) => t.state === "waiting" || t.state === "checking";

/** What has come in for a purchase, and gone out again. The balance keeps for which ones it was read. */
export const cameIn = (t: TopUp) => `${t.id} ${t.added} ${t.taken_back}`;

/** What the lines of the balance come to for a purchase. Undefined: there is none. */
export function booked({ id }: TopUp, lines: BalanceLine[] = []): bigint | undefined {
  const own = lines.filter((l) => l.topup === id);
  return own.length ? own.reduce((sum, l) => sum + BigInt(l.amount), 0n) : undefined;
}

/** The balance knows of a payment that the list of the orders does not know yet. */
export const isAhead = (t: TopUp, lines?: BalanceLine[]) =>
  t.added === "0" && t.taken_back === "0" && t.state !== "help" && t.state !== "closed" && booked(t, lines) !== undefined;

/**
 * A purchase beside the balance. The two are two answers, and either can be the newer one: the one that
 * knows first of a payment takes the other along. So nobody sees his new balance beside an order that still
 * asks for its money, nor an order that is added beside the balance of before.
 */
export function beside(t: TopUp, balance: Shown | null, failed: boolean): TopUp {
  const sum = booked(t, balance?.books.lines);
  if (isAhead(t, balance?.books.lines)) {
    return sum! > 0n ? { ...t, state: "added", added: String(sum) } : { ...t, state: "taken_back", taken_back: t.amount };
  }
  // That balance was read for the orders as they were before, and the next one is on its way.
  const before = balance?.moved && !balance.moved.split(",").includes(cameIn(t));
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

/**
 * What our own service says about buying tokens, and again while a payment is on its way.
 *
 * The address of the page only says which purchase its buyer has come back from
 * (`topup=<id>`). It says nothing about the result, and nothing here believes that it does:
 * our service reads that payment itself, and tells it only about a purchase of this
 * workspace. An id of somebody else, or an invented one, finds nothing.
 *
 * Somebody can pay in another tab, too. So when this page is in front again our service reads the
 * payment of the open order, and until it has answered the page is not `sure` that nobody has paid.
 */
export function useShop(workspace: string) {
  const named = useSearchParams()?.get("topup") ?? "";
  const back = UUID.test(named) ? named.toLowerCase() : "";
  const [shop, setShop] = React.useState<Shop | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [sure, setSure] = React.useState(false);
  const open = React.useRef("");
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    let gone = false;
    let looks = 0;
    let wait = SOON;
    let read = open.current || back; // the payment that our service shall read
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      let more = true;
      try {
        const now = await browserApi().get<Shop>(
          `${PATH}?workspace_id=${workspace}${read && `&returned=${read}`}`,
        );
        if (gone) return;
        setShop(now);
        setFailed(false);
        setSure(document.visibilityState === "visible");
        open.current = now.topups.find((t) => t.state === "waiting")?.id ?? "";
        seen.write(workspace, something(now));
        if (!now.topups.some((t) => t.id === read && onItsWay(t))) read = "";
        more = now.topups.some(onItsWay);
      } catch (e) {
        if (gone) return;
        setSure(false);
        // 404: there is nothing to buy here, not even a question about it.
        more = !(e instanceof ApiError && e.status === 404);
        setFailed(more && seen.read(workspace));
      }
      looks++;
      if (!read || looks > LOOKS_SOON) wait = Math.min(wait * 1.3, document.visibilityState === "visible" ? SEEN : UNSEEN);
      if (more) timer = setTimeout(look, wait);
    };
    void look();
    const turned = () => {
      setSure(false);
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
  return { shop, back, failed, sure, again };
}
