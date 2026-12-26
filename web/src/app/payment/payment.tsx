"use client";

import * as React from "react";
import type { Route } from "next";
import Link from "next/link";

import { PageHero } from "@/components/marketing/page-hero";
import { ApiError, browserApi } from "@/lib/api";
import { formatGrid } from "@/lib/grid";
import { UUID } from "@/lib/uuid";

/** All that our service tells somebody of whom it only knows the address he came back to. */
type Order = { state: string; amount: string };

/** One that nobody knows, or not yet. */
const UNKNOWN: Order = { state: "", amount: "0" };

/** So long after the first look comes the second one; each later one waits longer. */
const SOON = 4_000;

/** These can still become tokens by themselves. */
const goesOn = ({ state }: Order) => ["waiting", "checking", "help"].includes(state);

const BUTTON = "inline-flex items-center justify-center rounded-md px-4 py-2 text-sm font-medium transition-colors";

/** What became of the order that the address names, null before the first answer. */
function useOrder(workspace: string, id: string): Order | null {
  const known = UUID.test(workspace) && UUID.test(id);
  const [order, setOrder] = React.useState<Order | null>(known ? null : UNKNOWN);
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    if (!known) return;
    let gone = false;
    let wait = SOON;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      let more = true;
      try {
        const now = await browserApi().get<Order>(`/api/v1/payments/${id}?workspace_id=${workspace}`);
        if (gone) return;
        setOrder(now);
        more = goesOn(now);
      } catch (e) {
        if (gone) return;
        setOrder((last) => last ?? UNKNOWN);
        more = !(e instanceof ApiError && (e.status === 400 || e.status === 404));
      }
      if (more) timer = setTimeout(look, wait);
      wait = Math.min(wait * 1.3, 60_000);
    };
    void look();
    const visible = () => document.visibilityState === "visible" && again();
    document.addEventListener("visibilitychange", visible);
    return () => {
      gone = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", visible);
    };
  }, [known, workspace, id, asked]);
  return order;
}

function words(order: Order | null): [string, string] {
  const amount = formatGrid(order?.amount ?? "0");
  switch (order?.state) {
    case undefined:
      return ["One moment, we look at your payment.", ""];
    case "added":
      return [
        `${amount} are in your balance.`,
        "You see them on the device where you ordered, or here after you sign in.",
      ];
    case "checking":
    case "help":
      return [
        `Your payment for ${amount} is still being checked. Please do not pay again.`,
        "This page changes by itself when the tokens are in your balance. You can also close it: they come all the same.",
      ];
    case "waiting":
      return [
        `${amount} are not paid yet, as far as we know. If you have just paid, this changes in a moment.`,
        "If you have not paid, nothing was charged. After you sign in you can go on with the payment, or cancel the order.",
      ];
    default:
      return [
        "If you have paid, your payment is with Ping. You see the tokens in your balance on the device where you ordered, or here after you sign in.",
        "If you have not paid, nothing was charged. After you sign in you can go on with the payment, or cancel the order.",
      ];
  }
}

/** The page after a payment, for somebody who is not signed in on this device. */
export function Payment({ back }: { back: string }) {
  const query = new URLSearchParams(back.split("?")[1]);
  const [first, then] = words(useOrder(query.get("workspace") ?? "", query.get("topup") ?? ""));
  return (
    <>
      <PageHero eyebrow="Your payment" title="Thank you." subtitle={<p role="status">{first}</p>} />
      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <p className="max-w-2xl text-foreground">{then}</p>
          <div className="mt-6 flex flex-wrap gap-3">
            <Link
              href={`/account?${new URLSearchParams({ callbackUrl: back })}` as Route}
              className={`${BUTTON} bg-foreground text-background hover:bg-foreground/90`}
            >
              Sign in
            </Link>
            <Link href="/" className={`${BUTTON} border border-border bg-background text-foreground hover:bg-muted`}>
              Back to ioGrid
            </Link>
          </div>
        </div>
      </section>
    </>
  );
}
