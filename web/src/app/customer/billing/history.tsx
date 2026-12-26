"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { formatChange, formatGrid, formatPrice } from "@/lib/grid";
import type { BalanceLine, BalanceRun } from "@/lib/types";
import { Transfer } from "./send";
import { About, isOpen, nameOf, NotPaid, Notes } from "./orders";
import type { TopUp } from "./shop";
import { day, minutes } from "./words";

/** So many rows are there at first. */
const FIRST = 10;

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
    case "storage":
      return `What is saved in a phone, kept for a day${line.gb ? `, ${line.gb} GB` : ""}`;
    case "send":
      return `Sent to ${whose(line)}`;
    case "send_back":
      return `Came back, not sent to ${whose(line)}`;
    default:
      return "Changed";
  }
}

interface Row {
  at: string;
  line?: BalanceLine;
  top?: TopUp;
  /** So many days are together in it, and this is the first of them. */
  days?: { many: number; first: string };
}

const dayOf = (at: string) => at.slice(0, 10);

/** What is saved in phones is charged each day: with nothing between them, those days are one row. */
function daysTogether(rows: Row[]): Row[] {
  const out: Row[] = [];
  for (const row of rows) {
    const last = out.at(-1);
    if (row.line?.kind !== "storage" || last?.line?.kind !== "storage") {
      out.push(row);
      continue;
    }
    const before = last.days ?? { many: 1, first: last.at };
    out[out.length - 1] = {
      ...last,
      line: { ...last.line, amount: (BigInt(last.line.amount) + BigInt(row.line.amount)).toString() },
      days: { many: before.many + (dayOf(row.at) === dayOf(before.first) ? 0 : 1), first: row.at },
    };
  }
  return out;
}

/** Only an owner or admin of the workspace hears which wallet it was. */
const whose = (line: BalanceLine) => (line.ends_in ? `the wallet that ends in ${line.ends_in}` : "a member's wallet");

/** Today the time alone. */
function since(at: string): string {
  const begun = new Date(at);
  const today = begun.toDateString() === new Date().toDateString();
  return today ? begun.toLocaleTimeString(undefined, { timeStyle: "short" }) : day(at);
}

/**
 * Everything that came in and went out, once: first the orders that somebody still has to do
 * something about, then what runs now, which the ledger has no line for yet but the balance has taken off,
 * then the rest by its date. `shown` is the order that stands above already.
 */
export function History({
  workspace,
  topups,
  lines,
  network,
  runs = [],
  shown,
  sure = false,
  changed,
}: {
  workspace: string;
  topups: TopUp[];
  lines: BalanceLine[];
  /** Where a transfer to a wallet can be seen. */
  network?: string;
  runs?: BalanceRun[];
  shown?: string;
  /** Nobody has paid what waits for its money. */
  sure?: boolean;
  changed: (id: string, canceled: boolean) => void;
}) {
  const [all, setAll] = React.useState(false);
  const open = topups.filter((t) => isOpen(t) && t.id !== shown);
  const booked = new Set(lines.map((l) => l.topup));
  const each: Row[] = [
    ...lines.map((line) => ({ at: line.at, line, top: topups.find((t) => t.id === line.topup) })),
    // One that has a line stands there already, and one that was cancelled was nothing.
    ...topups
      .filter((t) => !isOpen(t) && t.state !== "given_up" && t.id !== shown && !booked.has(t.id))
      .map((top) => ({ at: top.created_at, line: undefined, top })),
  ].sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  const rows = daysTogether(each);
  if (!open.length && !runs.length && !rows.length) return null;
  return (
    <section aria-labelledby="lines" data-testid="history" className="space-y-4 rounded-md border border-border bg-card p-4">
      <h2 id="lines" className="text-sm font-medium">
        What came in and went out
      </h2>
      <ul aria-labelledby="lines" className="divide-y divide-border rounded-md border border-border">
        {open.map((t) => (
          <Order key={t.id} top={t}>
            {t.state === "waiting" ? <NotPaid workspace={workspace} top={t} sure={sure} changed={(yes) => changed(t.id, yes)} /> : null}
          </Order>
        ))}
        {runs.map((r) => (
          <li key={r.build_id} data-testid="runs" className="flex items-baseline justify-between gap-4 p-3 text-sm">
            <span>
              {r.phone ? "Phone in the browser" : "Build"}, runs since <time dateTime={r.since}>{since(r.since)}</time>
              <span className="block text-xs text-muted-foreground">{minutes(r.minutes)} so far</span>
            </span>
            <span className="shrink-0 font-medium tabular-nums">{formatChange(`-${r.amount}`)}</span>
          </li>
        ))}
        {(all ? rows : rows.slice(0, FIRST)).map(({ line, top, days }) =>
          line ? (
            <li key={line.id} data-testid="line" className="flex items-baseline justify-between gap-4 p-3 text-sm">
              <span>
                {days ? `What is saved in your phones, kept for ${days.many === 1 ? "a day" : `${days.many} days`}` : name(line)}
                {line.kind === "topup" && top?.amount === line.amount ? ` for ${formatPrice(top.price, top.currency)}` : ""}
                <span className="block text-xs text-muted-foreground">
                  {days && days.many > 1 ? (
                    <>
                      <time dateTime={days.first}>{day(days.first)}</time> to{" "}
                    </>
                  ) : null}
                  <time dateTime={line.at}>{day(line.at)}</time>
                  {line.state === "on_its_way" ? ". On its way" : ""}
                  {line.reason ? `. ${line.reason[0]!.toUpperCase()}${line.reason.slice(1)}` : ""}
                  {line.signature && network ? (
                    <>
                      . <Transfer signature={line.signature} network={network} />
                    </>
                  ) : null}
                  {line.kind === "topup" && top && (top.late || top.twice) ? (
                    <>
                      .<Notes top={{ ...top, taken_back: "0", test: false }} />
                    </>
                  ) : null}
                  {line.kind === "topup" && top?.receipt ? (
                    <a
                      href={top.receipt}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="ml-3 inline-block py-1 underline underline-offset-4"
                    >
                      Receipt{" "}
                      <span className="sr-only">
                        for {formatGrid(top.amount)}, {day(line.at)}, opens in a new tab
                      </span>
                    </a>
                  ) : null}
                </span>
              </span>
              <span className="shrink-0 font-medium tabular-nums">{formatChange(line.amount)}</span>
            </li>
          ) : top ? (
            <Order key={top.id} top={top} />
          ) : null,
        )}
      </ul>
      {!all && rows.length > FIRST ? (
        <Button type="button" variant="outline" onClick={() => setAll(true)}>
          Show older ones
        </Button>
      ) : null}
    </section>
  );
}

/** An order that is not in the balance, or not yet. */
function Order({ top, children }: { top: TopUp; children?: React.ReactNode }) {
  return (
    <li data-testid="top-up" data-state={top.state} className="space-y-2 p-3 text-sm">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4">
        <span>
          <span className="font-medium">{formatGrid(top.amount)}</span> for {formatPrice(top.price, top.currency)}
        </span>
        <strong className="font-medium">{nameOf(top)}</strong>
      </div>
      <p className="text-xs text-muted-foreground">
        <time dateTime={top.created_at}>{day(top.created_at)}</time>. <About top={top} />
      </p>
      {children}
    </li>
  );
}
