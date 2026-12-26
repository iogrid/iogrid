"use client";

import * as React from "react";
import { StatsCard } from "@/components/dashboard/stats-card";
import {
  ProviderEmptyState,
  PROVIDER_EMPTY_EARNINGS_SUBTITLE,
} from "@/components/dashboard/provider-empty-state";
import { Button } from "@/components/ui/button";
import { countOf, loadBuilds, stateOf, type Which } from "@/lib/earnings";
import {
  formatLedgerGrid,
  formatMoment,
  formatSpan,
  formatWhen,
  truncateMiddle,
} from "@/lib/format";
import { transactionUrl } from "@/lib/solana/explorer";
import { NOTHING_RUNS, runningNow } from "@/lib/running";
import { LIVE_MS, useFresh, useWhileSeen } from "@/lib/use-while-seen";
import { cn } from "@/lib/utils";
import { PayoutWalletCard } from "./wallet";
import type {
  EarningBuild,
  EarningBuildsPage,
  EarningState,
  EarningSum,
  OwnerEarnings,
  OwnerPayout,
  OwnerWallet,
  ProviderDashboard,
} from "@/lib/types";

/**
 * What the ledger has for the owner of the machines: his share of every build a
 * customer paid for, and where it is on its way to him (ADR 0009). It is asked again
 * while the page is open. A number that did not arrive is a dash.
 */
export function EarningsView() {
  const machines = useFresh<ProviderDashboard>("/api/v1/provide/dashboard", LIVE_MS);
  const hasNoMachine = machines.value?.has_provider === false;
  const { value: sums, failed, ask } = useFresh<OwnerEarnings>("/api/v1/provide/earnings");
  const mine = useFresh<OwnerWallet>("/api/v1/provide/earnings/wallet");
  const [which, setWhich] = React.useState<Which>({});

  // Who gave his machine away keeps what it earned.
  if (hasNoMachine && (sums ? sums.earned.builds === 0 : failed)) {
    return <ProviderEmptyState subtitle={PROVIDER_EMPTY_EARNINGS_SUBTITLE} />;
  }

  // An answer from before says nothing about now.
  const line = runningNow((!machines.failed && machines.value?.running) || NOTHING_RUNS, sums?.share);
  const held = sums && sums.held.builds > 0 ? sums.held : null;

  return (
    <div className="space-y-6">
      <div className="rounded-md border border-border bg-muted p-4 text-sm">
        {sums && !sums.stopped ? <p className="mb-1 font-medium">{whenPaid(sums, mine.value)}</p> : null}
        <p className="text-muted-foreground">
          You earn {sums ? `${sums.share} %` : "a share"} of what a customer pays
          for a build or a phone on your Mac, in GRID on a test network, without
          value.{sums && !sums.paying_out && sums.goes_to !== "balance" ? " It is kept for you here." : ""} What you order
          yourself earns nothing on your own Mac.
        </p>
      </div>
      {failed ? (
        <p role="status" className="text-sm text-muted-foreground">
          The server did not answer. This page asks again by itself.
        </p>
      ) : null}
      {sums?.stopped ? (
        <div role="alert" className="rounded-md border border-border-strong p-4 text-sm">
          Payouts to you are stopped while we look at your account. What you
          earned stays recorded.
        </div>
      ) : null}

      {/* Each keeps its place. An order that is paid part by part is in several of them, so
          only the first one says how many there are. */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-3">
        <SumCard label="Earned" sum={sums?.earned} hint={sums ? countOf(sums.earned.builds) : undefined} />
        <SumCard label="Waiting" sum={sums?.waiting} hint={whyItWaits(sums)} />
        <SumCard label="Can be paid out" sum={sums?.payable} hint={howItIsPaid(sums, mine.value)} />
        {sums?.credited ? (
          <SumCard label="In your balance" sum={sums.credited} hint="All that went into it so far. It pays for phones and builds." />
        ) : null}
        <SumCard label="On its way" sum={sums?.in_payout} hint="The transfer to your wallet is being made." />
        <SumCard label="Paid" sum={sums?.paid} hint="In your wallet." />
        {held ? <SumCard label="Held back" sum={held} hint="While an account is looked at." /> : null}
      </div>

      {line ? <p className="rounded-md border border-border p-4 text-sm font-medium">{line}</p> : null}

      <PayoutWalletCard
        mine={mine.value}
        failed={mine.failed}
        goesTo={sums?.goes_to}
        onChange={(now) => {
          mine.set(now);
          ask(); // where it goes from now on may be another place
        }}
      />

      {sums && sums.payouts.length > 0 ? (
        <Payouts
          payouts={sums.payouts}
          network={sums.network}
          onBuilds={(payout) => setWhich({ payout })}
        />
      ) : null}

      <Builds
        key={which.payout ?? which.state ?? "all"}
        which={which}
        onWhich={setWhich}
        network={sums?.network}
      />
    </div>
  );
}

/** When he is paid, as his wallet is now. */
function whenPaid({ paying_out: rule, goes_to: to }: OwnerEarnings, mine: OwnerWallet | null): string {
  if (to === "balance") return "What you earn goes into your balance by itself, after a while. There it pays for phones and builds.";
  if (!rule) return "Paying out is not open yet.";
  const often = `about every ${spell(rule.every_seconds)}, as soon as there is ${formatLedgerGrid(rule.from)} or more`;
  if (mine && !mine.wallet) return `Connect a wallet below. Then you are paid automatically, ${often}.`;
  if (mine?.wallet && !mine.wallet.usable) {
    return `Nothing is paid before ${formatWhen(mine.wallet.usable_at)}, when your new wallet is used. Then ${often}.`;
  }
  return `Paid to your wallet automatically, ${often}.`;
}

function whyItWaits(sums: OwnerEarnings | null): string | undefined {
  if (!sums) return undefined;
  const next = sums.next_payable_at ? ` The next is free at ${formatWhen(sums.next_payable_at)}.` : "";
  return `Kept for a while, in case the customer gets his money back.${next}`;
}

function howItIsPaid(sums: OwnerEarnings | null, mine: OwnerWallet | null): string | undefined {
  if (!sums) return undefined;
  if (sums.goes_to === "balance") {
    if (sums.stopped) return "Not while we look at your account.";
    return Number(sums.payable.amount) > 0
      ? "It goes into your balance by itself. If it stays here for more than an hour, we are looking at the Mac it comes from."
      : "It goes into your balance by itself.";
  }
  if (!sums.paying_out) return "As soon as paying out opens.";
  if (sums.stopped) return "Not while your payouts are stopped.";
  if (mine && !mine.wallet) return "As soon as you have a wallet.";
  if (mine?.wallet && !mine.wallet.usable) return `From ${formatWhen(mine.wallet.usable_at)} on, to your new wallet.`;
  const amount = Number(sums.payable.amount);
  if (amount > 0 && amount < Number(sums.paying_out.from)) {
    return `Less than ${formatLedgerGrid(sums.paying_out.from)}: it is paid with what you earn next.`;
  }
  return "It goes to your wallet by itself.";
}

function SumCard({ label, sum, hint }: { label: string; sum?: EarningSum; hint?: string }) {
  return <StatsCard label={label} value={sum ? formatLedgerGrid(sum.amount) : "—"} hint={sum && hint} />;
}

function Payouts({
  payouts,
  network,
  onBuilds,
}: {
  payouts: OwnerPayout[];
  network: string;
  onBuilds: (payout: string) => void;
}) {
  return (
    <section>
      <h2 className="text-lg font-semibold">Payouts</h2>
      {payouts.some((p) => p.signature) ? (
        <p className="mt-1 text-sm text-muted-foreground">
          Your wallet app may not list this test token yet. The link shows the
          transfer on the public explorer of the test network. There the token has
          a long number for a name, and your wallet may be called an account that
          does not exist: your GRID is there all the same.
        </p>
      ) : null}
      <ul className="mt-3 divide-y divide-border rounded-md border border-border">
        {payouts.map((p) => (
          <li key={p.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 p-3 text-sm">
            <span className="w-36">{formatMoment(p.paid_at ?? p.created_at)}</span>
            <span className="w-28 font-mono">{formatLedgerGrid(p.amount)}</span>
            <button type="button" className="py-1 underline" onClick={() => onBuilds(p.id)}>
              {countOf(p.builds)}
            </button>
            <span className="text-muted-foreground">
              to <span className="font-mono">{truncateMiddle(p.wallet, 4, 4)}</span>
            </span>
            <span className="sm:ml-auto">
              {p.returned_at ? (
                `Not sent${p.return_reason ? `: ${p.return_reason}` : ""}. It can be paid out again.`
              ) : p.signature ? (
                <Transaction signature={p.signature} network={network} />
              ) : (
                "On its way"
              )}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

const TABS: { label: string; state?: EarningState }[] = [
  { label: "All" },
  { label: "Waiting", state: "waiting" },
  { label: "Can be paid out", state: "payable" },
  { label: "In your balance", state: "credited" },
  { label: "On its way", state: "in_payout" },
  { label: "Paid", state: "paid" },
  { label: "Held back", state: "held" },
];

function Builds({
  which,
  onWhich,
  network,
}: {
  which: Which;
  onWhich: (which: Which) => void;
  network?: string;
}) {
  const [page, setPage] = React.useState<EarningBuildsPage | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [older, setOlder] = React.useState(false);
  /** How many the page shows at least, also when it asks again. */
  const shown = React.useRef(1);
  const turn = React.useRef(0);

  const ask = React.useCallback(async () => {
    const mine = ++turn.current;
    try {
      const next = await loadBuilds(which, (found) => found >= shown.current);
      if (mine !== turn.current) return;
      shown.current = Math.max(next.builds.length, 1);
      setPage(next);
      setFailed(false);
    } catch {
      if (mine === turn.current) setFailed(true);
    }
    if (mine === turn.current) setOlder(false);
  }, [which]);
  useWhileSeen(ask);

  const rows = page?.builds ?? [];
  return (
    <section>
      <h2 className="text-lg font-semibold">Builds and phones</h2>
      <div role="tablist" aria-label="Builds and phones" className="mt-3 flex flex-wrap gap-1">
        {TABS.map((tab) => {
          const selected = !which.payout && which.state === tab.state;
          return (
            <button
              key={tab.label}
              type="button"
              role="tab"
              aria-selected={selected}
              onClick={() => onWhich({ state: tab.state })}
              className={cn(
                "rounded-full px-3 py-2 text-xs font-medium sm:py-1",
                selected ? "bg-foreground text-background" : "bg-muted text-foreground",
              )}
            >
              {tab.label}
            </button>
          );
        })}
        {which.payout ? (
          <span role="tab" aria-selected className="rounded-full bg-foreground px-3 py-2 text-xs sm:py-1 font-medium text-background">
            One payout
          </span>
        ) : null}
      </div>
      <ul className="mt-3 divide-y divide-border rounded-md border border-border">
        {rows.map((b) => (
          <Build key={b.build_id} b={b} network={network} />
        ))}
        {rows.length === 0 || failed ? (
          <li className="p-4 text-sm text-muted-foreground">
            {failed
              ? "The server did not answer. This page asks again by itself."
              : page
                ? "Nothing here."
                : "Loading…"}
          </li>
        ) : null}
      </ul>
      {page?.more ? (
        <Button
          variant="outline"
          className="mt-3"
          disabled={older}
          onClick={() => {
            shown.current = rows.length + 1;
            setOlder(true);
            void ask();
          }}
        >
          {older ? "Loading…" : "Show older ones"}
        </Button>
      ) : null}
    </section>
  );
}

function Build({ b, network }: { b: EarningBuild; network?: string }) {
  const to = b.to ?? b.closed_at;
  const from = b.from ?? new Date(Date.parse(to) - b.minutes * 60_000).toISOString();
  const nothing = b.state === "refunded" || b.state === "own";
  return (
    <li className="grid gap-x-4 gap-y-1 p-3 text-sm sm:grid-cols-[2fr_2fr_3fr]">
      <div>
        {formatSpan(from, to)}
        <Small>
          {b.minutes} minute{b.minutes === 1 ? "" : "s"}
          {b.charged ? ` at ${formatLedgerGrid(String(Number(b.charged) / b.minutes))} each` : null}
        </Small>
      </div>
      <div>
        <span className="font-mono">{formatLedgerGrid(nothing ? "0" : b.amount)}</span>
        {b.charged ? <Small>{whatOf(b, formatLedgerGrid(b.charged))}</Small> : null}
      </div>
      <div className="sm:text-right">
        {b.running ? "Still running. " : null}
        {b.state === "paid" && b.signature && network ? (
          <Transaction signature={b.signature} network={network} />
        ) : (
          stateOf(b)
        )}
        <Small>
          <span className="font-mono" title={b.build_id}>
            {truncateMiddle(b.build_id, 8, 4)}
          </span>
        </Small>
      </div>
    </li>
  );
}

function whatOf(b: EarningBuild, charged: string): string {
  if (b.state === "own") return `You paid ${charged} yourself`;
  if (b.state === "refunded") return `The customer got ${charged} back`;
  return `${Math.round((Number(b.amount) / Number(b.charged)) * 100)} % of the ${charged} that the customer paid`;
}

function Small({ children }: { children: React.ReactNode }) {
  return <span className="block text-xs text-muted-foreground">{children}</span>;
}

function Transaction({ signature, network }: { signature: string; network: string }) {
  return (
    <>
      Paid,{" "}
      <a
        href={transactionUrl(signature, network)}
        target="_blank"
        rel="noreferrer"
        className="underline"
      >
        transaction <span className="font-mono">{truncateMiddle(signature, 6, 4)}</span>
      </a>
    </>
  );
}

/** "10 minutes", "24 hours". */
function spell(seconds: number): string {
  const [n, unit] =
    seconds % 3600 === 0 ? [seconds / 3600, "hour"] : [Math.ceil(seconds / 60), "minute"];
  return n === 1 ? unit : `${n} ${unit}s`;
}
