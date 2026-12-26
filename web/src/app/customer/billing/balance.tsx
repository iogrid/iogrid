"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { browserApi } from "@/lib/api";
import { formatChange, formatGrid } from "@/lib/grid";
import type { BalanceLine, CustomerBalance, CustomerCredit } from "@/lib/types";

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
 * still say everything else, so the page stands on them.
 */
interface Shown {
  books: CustomerBalance;
  now: CustomerCredit | null;
}

async function read(workspace: string): Promise<Shown> {
  const api = browserApi();
  const [books, now] = await Promise.all([
    api.get<CustomerBalance>(`/api/v1/customer/billing/balance?workspace_id=${workspace}`),
    api.get<CustomerCredit>(`/api/v1/customer/credit?workspace_id=${workspace}`).catch(() => null),
  ]);
  return { books: right(books), now: now && AMOUNT.test(now.balance) && AMOUNT.test(now.available) ? now : null };
}

/**
 * The tokens of a workspace. `moved` is anything that changes when a purchase has changed
 * them: then they are read again at once.
 */
function useBalance(workspace: string, moved: string) {
  const [balance, setBalance] = React.useState<Shown | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      if (document.visibilityState !== "hidden") {
        try {
          const now = await read(workspace);
          if (gone) return;
          setBalance(now);
          setFailed(false);
        } catch {
          if (gone) return;
          setFailed(true);
        }
      }
      timer = setTimeout(look, AGAIN);
    };
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
    };
  }, [workspace, moved, asked]);
  return { balance, failed, again };
}

const minutes = (n: number | bigint) => `${n.toLocaleString("en-US")} ${String(n) === "1" ? "minute" : "minutes"}`;

function name(line: BalanceLine): string {
  switch (line.kind) {
    case "grant":
      return "Credit from ioGrid";
    case "topup":
      return line.test ? "Tokens bought with a test payment" : "Tokens bought";
    case "takeback":
      return "Payment given back to you";
    case "refund":
      return line.phone ? "Given back for a phone in the browser" : "Given back for a build";
    case "close":
      return `${line.phone ? "Phone in the browser" : "Build"}, ${minutes(line.minutes ?? 0)}`;
    default:
      return "Changed";
  }
}

/** What a workspace has, what is held for running builds, and what came in and went out. */
export function Balance({ workspace, moved, sells }: { workspace: string; moved: string; sells: boolean }) {
  const { balance, failed, again } = useBalance(workspace, moved);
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
  const has = now ? BigInt(now.balance) : BigInt(books.available) + BigInt(books.reserved);
  const held = has - BigInt((now ?? books).available); // what runs now can still use it
  const price = WHOLE.test(books.price_per_minute) ? BigInt(books.price_per_minute) : 0n;
  const never = has === 0n && held === 0n && books.lines.length === 0;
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
                : price > 0n
                  ? `Enough for ${minutes(has / price)} of an iPhone build or an iPhone in the browser.`
                  : null}
          </p>
        </div>
        {sells ? (
          <Button asChild className="w-full sm:w-auto">
            <a href="#buy">Buy tokens</a>
          </Button>
        ) : null}
      </div>
      {held > 0n ? (
        <p data-testid="held" className="text-sm">
          <strong className="font-medium">{formatGrid(String(held))}</strong> of them are held for what runs now. You pay only for
          the minutes it takes.
          {now ? null : " Those minutes are not taken off yet: they cannot be read right now."}
        </p>
      ) : null}
      {books.frozen || now?.frozen ? (
        <p role="alert" className="rounded-md border border-warning p-3 text-sm">
          These tokens cannot be used right now. Write to us, and we tell you why.
        </p>
      ) : books.low && !never && has >= 0n ? (
        <p role="status" data-testid="low" className="rounded-md border border-warning p-3 text-sm">
          {held > 0n
            ? "Little of it is free for something new. A build that could need more than that does not start."
            : "Only a little is left. A build that could need more than you have does not start."}
        </p>
      ) : null}
      {books.lines.length ? <Lines list={books.lines} /> : null}
      <p role="status" className={failed ? "text-xs text-muted-foreground" : "sr-only"}>
        {failed ? "These numbers are not the newest: there is no answer right now. This page keeps trying." : ""}
      </p>
    </section>
  );
}

function Lines({ list }: { list: BalanceLine[] }) {
  return (
    <div>
      <h3 id="lines" className="text-sm font-medium">
        What came in and went out
      </h3>
      <ul aria-labelledby="lines" className="mt-2 divide-y divide-border rounded-md border border-border">
        {list.map((l) => (
          <li key={l.id} data-testid="line" className="flex items-baseline justify-between gap-4 p-3 text-sm">
            <span>
              {name(l)}
              <time dateTime={l.at} className="block text-xs text-muted-foreground">
                {new Date(l.at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}
              </time>
            </span>
            <span className="shrink-0 font-medium tabular-nums">{formatChange(l.amount)}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
