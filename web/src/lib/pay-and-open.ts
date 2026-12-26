"use client";

import * as React from "react";

import { PATH, type Shop, type TopUp } from "@/app/customer/billing/shop";
import { GRID } from "@/design/amount";
import { ApiError, browserApi } from "@/lib/api";
import { inTime } from "@/lib/in-time";
import { UUID } from "@/lib/uuid";

/**
 * Pay, and then the phone opens. The payment is one purchase like each other: our service orders it, he pays on the
 * page of Ping, and Ping sends him back to his balance with the number of the purchase in the address. This browser
 * remembers for which phone it was, so from there he goes on into the phone. Nothing of it is believed: the phone
 * opens when our service says that this purchase has arrived.
 */

const AMOUNT = 25n * GRID;

export interface Offer {
  shop: Shop;
  units: number;
  /** "25" */
  grid: string;
  /** "2 dollars" */
  price: string;
}

/** "2 dollars", "2.50 dollars", "€2.00" */
function money(cents: number, currency: string): string {
  if (currency.toUpperCase() !== "USD") return (cents / 100).toLocaleString("en-US", { style: "currency", currency });
  return cents % 100 ? `${(cents / 100).toFixed(2)} dollars` : `${cents / 100} ${cents === 100 ? "dollar" : "dollars"}`;
}

/** The smallest purchase that is worth it. Undefined: nothing is sold here right now. */
export function offerOf(shop: Shop | null): Offer | undefined {
  if (!shop?.sells || shop.broken || !/^[1-9]\d*$/.test(shop.unit)) return undefined;
  const unit = BigInt(shop.unit);
  const units = Math.min(shop.max_units, Math.max(shop.min_units, Number((AMOUNT + unit - 1n) / unit)));
  return { shop, units, grid: ((BigInt(units) * unit) / GRID).toLocaleString("en-US"), price: money(units * shop.unit_price, shop.currency) };
}

/** "4 cents", for an amount of GRID. */
export function inCents({ shop }: Offer, nano: bigint): string | undefined {
  if (shop.currency.toUpperCase() !== "USD") return undefined;
  const cents = (Number(nano) / Number(shop.unit)) * shop.unit_price;
  return cents >= 1 && Number.isInteger(Math.round(cents * 100) / 100) ? `${Math.round(cents)} ${Math.round(cents) === 1 ? "cent" : "cents"}` : undefined;
}

/** What is sold to this workspace, once. Null: nobody can say it, or only an owner may buy. */
export function useOffer(workspace: string): Offer | undefined {
  const [shop, setShop] = React.useState<Shop | null>(null);
  React.useEffect(() => {
    let gone = false;
    readShop(workspace).then(
      (now) => !gone && setShop(now),
      () => {}, // then no button promises a price
    );
    return () => {
      gone = true;
    };
  }, [workspace]);
  return React.useMemo(() => offerOf(shop), [shop]);
}

const readShop = (workspace: string, topup = "") => inTime(browserApi().get<Shop>(`${PATH}?${new URLSearchParams({ workspace_id: workspace, ...(topup && { returned: topup }) })}`));

/** What a purchase is for. */
interface Wish {
  topup: string;
  phone: string;
  workspace: string;
  at: number;
}

const WISH = "iogrid-pays-for-phone";
/** After that he has something else in mind. */
const AN_HOUR = 60 * 60_000;

/**
 * Orders the GRID and leads to the page where he pays. `id` is the same for each press until there is an answer: a second
 * press, or one more try after a lost connection, is the same purchase.
 */
export async function payAndOpen(offer: Offer, workspace: string, phone: string, id: string): Promise<void> {
  const top = await browserApi().post<TopUp>(PATH, { id, workspace_id: workspace, units: offer.units });
  if (!top.pay_at) throw new ApiError(0, "no_page_to_pay", "");
  try {
    localStorage.setItem(WISH, JSON.stringify({ topup: top.id, phone, workspace, at: Date.now() } satisfies Wish));
  } catch {
    // Then he comes back to his balance, and opens the phone himself.
  }
  window.location.assign(top.pay_at);
}

/** Back from the page of Ping with this purchase: the phone it was for. Once. */
export function takeWish(topup: string): Wish | undefined {
  try {
    const wish = JSON.parse(localStorage.getItem(WISH) ?? "null") as Wish | null;
    if (!wish || wish.topup !== topup || !UUID.test(topup) || !/^[0-9a-f]{32}$/.test(wish.phone)) return undefined;
    localStorage.removeItem(WISH);
    return Date.now() - wish.at < AN_HOUR ? wish : undefined;
  } catch {
    return undefined;
  }
}

const PAID = "iogrid-phone-is-paid";

/** For the page of the phone: he has paid for it a moment ago, in this tab. An address alone says nothing. */
export function markPaid({ phone, topup }: Wish): void {
  try {
    sessionStorage.setItem(PAID, `${phone} ${topup}`);
  } catch {
    // Then the phone's page shows its button.
  }
}
export function paidFor(phone: string): string | undefined {
  try {
    const [of, topup] = (sessionStorage.getItem(PAID) ?? "").split(" ");
    return of === phone ? topup : undefined;
  } catch {
    return undefined;
  }
}
export function forgetPaid(): void {
  try {
    sessionStorage.removeItem(PAID);
  } catch {
    // Nothing was kept.
  }
}

const LOOKS = 3_000;
/** Whoever has paid is told of within these looks. After them he has come back without. */
const PATIENCE = 5;

/** `unpaid`: he has come back and has not paid, and still can. */
export type Arrival = "here" | "unpaid" | "none" | "help";

/** How it stands with a purchase: our service reads the payment itself. It is told when that is known, and each time it is another one. */
export function useArrival(workspace: string, topup: string | undefined, told: (is: Arrival, top?: TopUp) => void): void {
  const tell = React.useRef(told);
  tell.current = told;
  React.useEffect(() => {
    if (!topup) return;
    let gone = false;
    let looks = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      const top = await readShop(workspace, topup).then(
        (shop) => shop.topups.find((t) => t.id === topup) ?? null,
        () => undefined, // it asks again
      );
      if (gone) return;
      looks++;
      switch (top === null ? "gone" : top?.state) {
        case "added":
          return tell.current("here", top!);
        case "help":
          return tell.current("help", top!);
        case "waiting":
          if (looks === PATIENCE) tell.current("unpaid", top!);
          break;
        case "checking":
        case undefined:
          break;
        default:
          return tell.current("none");
      }
      timer = setTimeout(look, LOOKS);
    };
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
    };
  }, [workspace, topup]);
}
