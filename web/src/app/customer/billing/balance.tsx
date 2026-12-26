"use client";

import * as React from "react";
import Link from "next/link";

import { Button } from "@/components/ui/button";
import { browserApi } from "@/lib/api";
import { formatGrid } from "@/lib/grid";
import { howLong, LITTLE, phonesOf } from "@/lib/phones";
import type { CustomerBalance, CustomerCredit } from "@/lib/types";
import { enoughFor } from "./words";

/** How often the numbers are read again while somebody looks at them. */
const AGAIN = 20_000;

/** Less than nothing is possible: a payment was given back after its tokens were used. */
const AMOUNT = /^-?\d+$/;
const WHOLE = /^\d+$/;

/** An answer that is not a balance is a mistake to show, never "0 GRID". */
function right(b: CustomerBalance): CustomerBalance {
  if (!AMOUNT.test(b?.available) || !WHOLE.test(b.reserved) || !Array.isArray(b.lines)) {
    throw new Error("not a balance");
  }
  return b;
}

/**
 * What the page shows. `now` counts the minutes of what runs now, and comes from the service
 * that starts builds. The books know them only when it has ended; without that service they
 * still say everything else, so the page stands on them. `moved` is what the purchases were
 * when it was read.
 */
export interface Shown {
  books: CustomerBalance;
  now: CustomerCredit | null;
  moved: string;
}

/** What the lines of the books come to, for each of the two. */
const booked = (b: CustomerBalance | CustomerCredit) => BigInt(b.available) + BigInt(b.reserved);

async function read(workspace: string, moved: string, once = false): Promise<Shown> {
  const api = browserApi();
  const [books, now] = await Promise.all([
    api.get<CustomerBalance>(`/api/v1/customer/billing/balance?workspace_id=${workspace}`),
    api.get<CustomerCredit>(`/api/v1/customer/credit?workspace_id=${workspace}`).catch(() => null),
  ]);
  if (!now || !AMOUNT.test(now.balance) || !AMOUNT.test(now.available)) return { books: right(books), now: null, moved };
  // Something was booked between the two answers: a phone would have two lines, or none.
  if (!once && WHOLE.test(now.reserved) && booked(right(books)) !== booked(now)) return read(workspace, moved, true);
  return { books: right(books), now, moved };
}

/**
 * The tokens of a workspace. `moved` is anything that changes when a purchase has changed
 * them: then they are read again at once.
 */
export function useBalance(workspace: string, moved: string) {
  const [balance, setBalance] = React.useState<Shown | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      clearTimeout(timer);
      if (document.visibilityState !== "hidden") {
        try {
          const now = await read(workspace, moved);
          if (gone) return;
          setBalance(now);
          setFailed(false);
        } catch {
          if (gone) return;
          setFailed(true);
        }
      }
      clearTimeout(timer);
      timer = setTimeout(look, AGAIN);
    };
    // Whoever comes back from his phone reads what is there now, not what was there before it.
    const seen = () => {
      if (document.visibilityState !== "hidden") void look();
    };
    const kept = (e: PageTransitionEvent) => {
      if (e.persisted) seen();
    };
    document.addEventListener("visibilitychange", seen);
    window.addEventListener("pageshow", kept);
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", seen);
      window.removeEventListener("pageshow", kept);
    };
  }, [workspace, moved, asked]);
  return { balance, failed, again };
}

/** All of it, with what is held for what runs now. */
export const total = ({ books, now }: Shown) =>
  now ? BigInt(now.balance) : BigInt(books.available) + BigInt(books.reserved);

/** What a minute costs, 0 when nobody can say it. */
export const pricePerMinute = ({ books }: Shown) =>
  WHOLE.test(books.price_per_minute) ? BigInt(books.price_per_minute) : 0n;

/** Whether it is enough to open a phone or to start a build. */
export function opens(balance: Shown): boolean {
  const has = total(balance);
  return has > 0n && has >= pricePerMinute(balance) && !balance.books.frozen && !balance.now?.frozen;
}

/**
 * What a workspace has, for how long that is enough, and what is held for what runs now. The
 * hold ends when the machine has given back the phone, up to a minute after the phone itself:
 * so the words have to be right with a phone and without one.
 */
export function Balance({
  workspace,
  read: { balance, failed, again },
  sells,
  label,
}: {
  workspace: string;
  read: ReturnType<typeof useBalance>;
  sells: boolean;
  /** What the page of Ping calls this balance. */
  label?: string;
}) {
  if (!balance) {
    return (
      <section
        data-testid="balance"
        className="rounded-md border border-border bg-card p-4 text-sm text-muted-foreground"
        role={failed ? "alert" : "status"}
      >
        {failed ? (
          <>
            <p className="text-foreground">Your balance cannot be read right now. Your tokens are not lost.</p>
            <Button className="mt-3" variant="outline" onClick={again}>
              Try again
            </Button>
          </>
        ) : (
          "Loading your balance…"
        )}
      </section>
    );
  }
  const { books, now } = balance;
  const has = total(balance);
  const held = has - BigInt((now ?? books).available); // what runs now can still use it
  const price = pricePerMinute(balance);
  /** For how many minutes what runs now can go on. Undefined: nobody can say it. */
  const lasts = now?.minutes?.open !== undefined ? BigInt(now.minutes.open) : price > 0n ? has / price : undefined;
  const never = has === 0n && held === 0n && books.lines.length === 0;
  const frozen = books.frozen || now?.frozen;
  const buys = sells && !frozen;
  return (
    <section
      data-testid="balance"
      aria-labelledby="balance"
      className="space-y-4 rounded-md border border-border bg-card p-4"
    >
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h2 id="balance" className="text-sm font-medium">
            Your tokens
          </h2>
          <p data-testid="available" className="mt-1 text-3xl font-semibold tabular-nums">
            {formatGrid(String(has))}
          </p>
          <p className="mt-1 text-sm text-muted-foreground">
            {never
              ? "There are no tokens here yet."
              : has < 0n
                ? "A payment was given back after its tokens were used. The next tokens you buy fill this up first."
                : enoughFor(has, price, now)}
          </p>
          {label ? (
            <p data-testid="sign" className="mt-1 text-xs text-muted-foreground">
              {label}
            </p>
          ) : null}
        </div>
        {opens(balance) ? (
          <Button asChild className="w-full sm:w-auto">
            <Link href={phonesOf(workspace)}>Open a phone</Link>
          </Button>
        ) : buys ? (
          <Button asChild className="w-full sm:w-auto">
            <a href="#buy">Buy tokens</a>
          </Button>
        ) : null}
      </div>
      {held > 0n ? (
        <p data-testid="held" className="text-sm">
          <strong className="font-medium">{formatGrid(String(held))}</strong> of them are set aside for a phone or a build. They
          are still yours: only its minutes are taken off, and the rest is free again up to a minute after it ends.
          {now ? null : " Its minutes are not taken off yet: they cannot be read right now."}
        </p>
      ) : null}
      {frozen ? (
        <p role="alert" className="rounded-md border border-warning p-3 text-sm">
          These tokens cannot be used right now. Write to us, and we tell you why.
        </p>
      ) : held > 0n && lasts !== undefined && lasts < LITTLE ? (
        <p role="status" data-testid="low" className="rounded-md border border-warning p-3 text-sm">
          {lasts <= 0n ? "Your tokens are nearly used up." : `Your tokens are enough for ${howLong(lasts)} more.`} A phone
          is paused when they are used up, and goes on when you have bought more.
          {buys ? (
            <>
              {" "}
              <a href="#buy" className="font-medium underline underline-offset-4">
                Buy tokens
              </a>
            </>
          ) : null}
        </p>
      ) : null}
      <p role="status" className={failed ? "text-xs text-muted-foreground" : "sr-only"}>
        {failed ? "These numbers are not the newest: there is no answer right now. This page keeps trying." : ""}
      </p>
    </section>
  );
}
