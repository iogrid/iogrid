"use client";

import * as React from "react";

import Link from "next/link";

import { Button } from "@/components/ui/button";
import { stateOf } from "@/lib/earnings";
import { formatChange, formatGrid, formatPrice } from "@/lib/grid";
import type { BalanceLine, BalanceRun, EarningBuild, EarningBuildsPage, OwnerPayout } from "@/lib/types";
import { Transfer } from "./send";
import { About, isOpen, nameOf, NotPaid, Notes } from "./orders";
import type { TopUp } from "./shop";
import { day, minutes } from "./words";

/** So many rows are there at first. */
const FIRST = 10;

/** What a line of the books is, in a few words. */
export function lineName(line: BalanceLine): string {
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
    case "earned":
      return "Earned with a Mac";
    default:
      return "Changed";
  }
}

const TITLES: Record<string, string> = {
  grant: "Present",
  topup: "Payment",
  takeback: "Payment",
  storage: "Phones",
  send: "Sent",
  send_back: "Came back",
  earned: "Mac",
};

/** The same in one word, for Home. */
export function lineTitle(line: BalanceLine): string {
  if (line.kind === "close" || line.kind === "refund") return line.phone ? "Phone" : "Build";
  return TITLES[line.kind] ?? "Changed";
}

interface Row {
  at: string;
  line?: BalanceLine;
  top?: TopUp;
  /** What he has earned, and what of it has gone to his own wallet. */
  build?: EarningBuild;
  payout?: OwnerPayout;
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
 * then the rest by its date. `shown` is the order that stands above already. For whoever has earned
 * something his builds and phones stand between them, and what was paid out of it.
 */
export function History({
  workspace,
  topups,
  lines,
  network,
  runs = [],
  shown,
  sure,
  earned,
  payouts = [],
  silent = false,
  changed,
}: {
  workspace: string;
  topups: TopUp[];
  lines: BalanceLine[];
  /** Where a transfer to a wallet can be seen. */
  network?: string;
  runs?: BalanceRun[];
  shown?: string;
  /** The orders of which we know that nobody has paid them. */
  sure?: ReadonlySet<string>;
  /** The newest builds and phones that he has earned with. */
  earned?: EarningBuildsPage;
  payouts?: OwnerPayout[];
  /** They cannot be read. */
  silent?: boolean;
  changed: (id: string, canceled: boolean) => void;
}) {
  const [all, setAll] = React.useState(false);
  const open = topups.filter((t) => isOpen(t) && t.id !== shown);
  const booked = new Set(lines.map((l) => l.topup));
  const each: Row[] = [
    // What went from his builds into the balance is no second income: the builds stand here themselves.
    ...lines
      .filter((line) => !(earned && line.kind === "earned"))
      .map((line) => ({ at: line.at, line, top: topups.find((t) => t.id === line.topup) })),
    ...(earned?.builds ?? []).filter((b) => !NOTHING.has(b.state)).map((build) => ({ at: build.closed_at, build })),
    // One that came back is still his, and stands with his builds.
    ...payouts.filter((p) => !p.returned_at).map((payout) => ({ at: payout.paid_at ?? payout.created_at, payout })),
    // One that has a line stands there already, and one that was cancelled was nothing.
    ...topups
      .filter((t) => !isOpen(t) && t.state !== "given_up" && t.id !== shown && !booked.has(t.id))
      .map((top) => ({ at: top.created_at, top })),
  ].sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
  const rows = daysTogether(each);
  if (!open.length && !runs.length && !rows.length && !silent) return null;
  return (
    <section aria-labelledby="lines" data-testid="history" className="space-y-4 rounded-md border border-border bg-card p-4">
      <h2 id="lines" className="text-sm font-medium">
        What came in and went out
      </h2>
      <ul aria-labelledby="lines" className="divide-y divide-border rounded-md border border-border">
        {open.map((t) => (
          <Order key={t.id} top={t}>
            {t.state === "waiting" ? (
              <>
                <NotPaid workspace={workspace} top={t} sure={!!sure?.has(t.id)} changed={(yes) => changed(t.id, yes)} />
                {t.pay_at ? (
                  <p role="status" className="text-xs text-muted-foreground">
                    {sure?.has(t.id) ? "We have no payment for it yet." : "One moment: we are looking whether it is paid already."}
                  </p>
                ) : null}
              </>
            ) : null}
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
        {(all ? rows : rows.slice(0, FIRST)).map(({ line, top, days, build, payout }) =>
          line ? (
            <li key={line.id} data-testid="line" className="flex items-baseline justify-between gap-4 p-3 text-sm">
              <span>
                {days ? `What is saved in your phones, kept for ${days.many === 1 ? "a day" : `${days.many} days`}` : lineName(line)}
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
          ) : build ? (
            <Income key={build.build_id} build={build} />
          ) : payout ? (
            <PaidOut key={payout.id} payout={payout} network={network} />
          ) : null,
        )}
      </ul>
      {silent ? (
        <p role="status" className="text-sm text-muted-foreground">
          What you earned with your Mac is missing here: it cannot be read right now. This page keeps trying.
        </p>
      ) : null}
      {!all && rows.length > FIRST ? (
        <Button type="button" variant="outline" onClick={() => setAll(true)}>
          Show older ones
        </Button>
      ) : earned?.more ? (
        <p className="text-sm text-muted-foreground">
          What you earned before that stands on{" "}
          <Link href="/balance/earned" className="font-medium text-foreground underline underline-offset-4">
            Earnings
          </Link>
          .
        </p>
      ) : null}
    </section>
  );
}

/** Builds and phones that earned him nothing. */
const NOTHING = new Set<EarningBuild["state"]>(["own", "refunded", "unknown"]);

/** A build or a phone of a customer on one of his Macs. */
function Income({ build }: { build: EarningBuild }) {
  return (
    <li data-testid="earned" className="flex items-baseline justify-between gap-4 p-3 text-sm">
      <span>
        Earned with your Mac, {minutes(build.minutes)}
        <span className="block text-xs text-muted-foreground">
          <time dateTime={build.closed_at}>{day(build.closed_at)}</time>. {build.running ? "Still running. " : ""}
          {stateOf(build)}
        </span>
      </span>
      <span className="shrink-0 font-medium tabular-nums">{formatChange(build.amount)}</span>
    </li>
  );
}

function PaidOut({ payout, network }: { payout: OwnerPayout; network?: string }) {
  const at = payout.paid_at ?? payout.created_at;
  return (
    <li data-testid="paid-out" className="flex items-baseline justify-between gap-4 p-3 text-sm">
      <span>
        Paid out to your own wallet that ends in {payout.wallet.slice(-4)}
        <span className="block text-xs text-muted-foreground">
          <time dateTime={at}>{day(at)}</time>
          {payout.paid_at ? "" : ". On its way"}
          {payout.signature && network ? (
            <>
              . <Transfer signature={payout.signature} network={network} />
            </>
          ) : null}
        </span>
      </span>
      <span className="shrink-0 font-medium tabular-nums">{formatChange(`-${payout.amount}`)}</span>
    </li>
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
