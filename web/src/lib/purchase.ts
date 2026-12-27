"use client";

import * as React from "react";

import type { Shop, TopUp } from "@/components/balance/shop";
import { ApiError } from "@/lib/api";

/**
 * One purchase of GRID stays one. Our service makes an order for each id that it does not know, and gives the same order
 * back for one that it does. So a page keeps the id until there is an answer: a second press, or one more try after a
 * lost connection, is the same purchase. This tab keeps it too, for a page that is loaded again in the middle of it.
 * An id belongs to one number of GRID at one price: whoever asks for something else makes another purchase.
 */
interface Kept {
  id: string;
  workspace: string;
  units: number;
  /** Of the whole purchase, as he has read it before his press. */
  price: number;
  at: number;
}

/** Which button it came from: each asks for amounts of its own. */
type From = "balance" | "phone";

const place = (from: From) => `iogrid-order-${from}`;
/** After that it is another purchase, also when nobody ever answered. */
const AN_HOUR = 60 * 60_000;

/** An answer that ends this purchase. Without an answer nobody knows, and then it goes on. */
export const isRefused = (e: unknown) => e instanceof ApiError && e.status < 500;

/**
 * Whether one more press is still for this order: it asks for the same, and he can pay it. Our service names an order
 * only when Ping has answered for it. Of one that it does not name we know what we have asked for ourselves.
 */
function goesOn(kept: Kept, units: number, shop: Shop): boolean {
  const order = shop.topups.find((t) => t.id === kept.id);
  const was = order ?? kept;
  return was.units === units && was.price === units * shop.unit_price && (!order || (order.state === "waiting" && !!order.pay_at));
}

export function usePurchase(workspace: string, from: From) {
  /** Undefined: this page has not looked yet. Null: the next press is a new purchase. */
  const kept = React.useRef<Kept | null>();
  return React.useMemo(
    () => ({
      /** The id for this press. It is kept before the order goes out. */
      id(units: number, shop: Shop): string {
        if (kept.current === undefined) kept.current = read(workspace, from);
        if (!kept.current || !goesOn(kept.current, units, shop))
          kept.current = { id: crypto.randomUUID(), workspace, units, price: units * shop.unit_price, at: Date.now() };
        write(from, kept.current);
        return kept.current.id;
      },
      /** It is ordered. On this page the next press is a new one. A page that is loaded again before the one of Ping has come goes on with it. */
      answered(order: TopUp) {
        kept.current = null;
        if (!order.pay_at) write(from, null);
      },
      over() {
        kept.current = null;
        write(from, null);
      },
    }),
    [workspace, from],
  );
}

function read(workspace: string, from: From): Kept | null {
  try {
    const was = JSON.parse(sessionStorage.getItem(place(from)) ?? "null") as Kept | null;
    return was && was.workspace === workspace && Date.now() - was.at < AN_HOUR ? was : null;
  } catch {
    return null;
  }
}

function write(from: From, kept: Kept | null): void {
  try {
    if (kept) sessionStorage.setItem(place(from), JSON.stringify(kept));
    else sessionStorage.removeItem(place(from));
  } catch {
    // Then only this page keeps it.
  }
}
