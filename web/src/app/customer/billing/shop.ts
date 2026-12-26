"use client";

import * as React from "react";
import { useSearchParams } from "next/navigation";

import { ApiError, browserApi } from "@/lib/api";
import { UUID } from "@/lib/uuid";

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
 */
export function useShop(workspace: string) {
  const named = useSearchParams()?.get("topup") ?? "";
  const back = UUID.test(named) ? named.toLowerCase() : "";
  const [shop, setShop] = React.useState<Shop | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    let gone = false;
    let looks = 0;
    let wait = SOON;
    let read = back; // the payment that our service shall read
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
        seen.write(workspace, something(now));
        if (!now.topups.some((t) => t.id === read && onItsWay(t))) read = "";
        more = now.topups.some(onItsWay);
      } catch (e) {
        if (gone) return;
        // 404: there is nothing to buy here, not even a question about it.
        more = !(e instanceof ApiError && e.status === 404);
        setFailed(more && seen.read(workspace));
      }
      looks++;
      if (!read || looks > LOOKS_SOON) wait = Math.min(wait * 1.3, 60_000);
      if (more) timer = setTimeout(look, wait);
    };
    void look();
    const visible = () => document.visibilityState === "visible" && again();
    document.addEventListener("visibilitychange", visible);
    return () => {
      gone = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", visible);
    };
  }, [workspace, back, asked]);
  return { shop, back, failed, again };
}
