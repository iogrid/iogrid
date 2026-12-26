"use client";

import * as React from "react";
import { toast } from "sonner";
import { StatsCard } from "@/components/dashboard/stats-card";
import {
  ProviderEmptyState,
  PROVIDER_EMPTY_EARNINGS_SUBTITLE,
} from "@/components/dashboard/provider-empty-state";
import { Button } from "@/components/ui/button";
import { browserApi } from "@/lib/api";
import { countOf } from "@/lib/earnings";
import { formatLedgerGrid, formatMoment, truncateMiddle } from "@/lib/format";
import { transactionUrl } from "@/lib/solana/explorer";
import { useProviderOwnership } from "@/lib/use-provider-ownership";
import { cn } from "@/lib/utils";
import { PayoutWalletCard } from "./wallet";
import type {
  EarningBuild,
  EarningBuildsPage,
  EarningState,
  EarningSum,
  OwnerEarnings,
  OwnerPayout,
} from "@/lib/types";

/** What the list below the figures shows: every build, one state, or one payout. */
interface Which {
  state?: EarningState;
  payout?: string;
}

/**
 * What the ledger has for the owner of the machines: his share of every build a
 * customer paid for, and where it is on its way to him (ADR 0009). A number that
 * did not arrive is a dash.
 */
export function EarningsView() {
  // null while it loads: ask at once.
  const hasNoMachine = useProviderOwnership().hasProvider === false;
  const [sums, setSums] = React.useState<OwnerEarnings | null>(null);
  const [failed, setFailed] = React.useState(false);
  const [which, setWhich] = React.useState<Which>({});

  React.useEffect(() => {
    browserApi()
      .get<OwnerEarnings>("/api/v1/provide/earnings")
      .then(setSums)
      .catch((err) => {
        setFailed(true);
        toast.error(`Failed to load earnings: ${err.message}`);
      });
  }, []);

  // Who gave his machine away keeps what it earned.
  if (hasNoMachine && (failed || sums?.earned.builds === 0)) {
    return <ProviderEmptyState subtitle={PROVIDER_EMPTY_EARNINGS_SUBTITLE} />;
  }

  const some = (sum?: EarningSum) => (sum && sum.builds > 0 ? sum : null);
  const onItsWay = some(sums?.in_payout);
  const held = some(sums?.held);
  const rule = sums?.paying_out;

  return (
    <div className="space-y-6">
      <div className="rounded-md border border-border bg-muted p-4 text-sm">
        {sums ? (
          <p className="mb-1 font-medium">
            {rule
              ? `Paid to your wallet about every ${spell(rule.every_seconds)}, from ${formatLedgerGrid(rule.from)} on.`
              : "Paying out is not open yet."}
          </p>
        ) : null}
        <p className="text-muted-foreground">
          You earn {sums ? `${sums.share} %` : "a share"} of what a customer pays
          for a build or a phone on your Mac, in GRID on a test network, without
          value.{sums && !rule ? " It is kept for you here." : ""} What you order
          yourself earns nothing on your own Mac.
        </p>
      </div>
      {sums?.stopped ? (
        <div role="alert" className="rounded-md border border-border-strong p-4 text-sm">
          Payouts to you are stopped while we look at your account. What you
          earned stays recorded.
        </div>
      ) : null}

      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4">
        <SumCard label="Earned" sum={sums?.earned} />
        <SumCard label="Waiting" sum={sums?.waiting} note={nextOn(sums)} />
        <SumCard
          label="Can be paid out"
          sum={sums?.payable}
          note={sums && !rule ? "as soon as paying out opens" : undefined}
        />
        {held ? <SumCard label="Held back" sum={held} /> : null}
        {onItsWay ? <SumCard label="On its way" sum={onItsWay} /> : null}
        <SumCard label="Paid" sum={sums?.paid} />
      </div>

      <PayoutWalletCard />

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

function SumCard({ label, sum, note }: { label: string; sum?: EarningSum; note?: string }) {
  return (
    <StatsCard
      label={label}
      value={sum ? formatLedgerGrid(sum.amount) : "—"}
      hint={sum ? [countOf(sum.builds), note].filter(Boolean).join(", ") : undefined}
    />
  );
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
      <p className="mt-1 text-sm text-muted-foreground">
        Your wallet app may not list this test token yet. The link shows the
        transfer on the public explorer of the test network.
      </p>
      <ul className="mt-3 divide-y divide-border rounded-md border border-border">
        {payouts.map((p) => (
          <li key={p.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 p-3 text-sm">
            <span className="w-28">{day(p.paid_at ?? p.created_at)}</span>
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
  const [rows, setRows] = React.useState<EarningBuild[]>([]);
  // The build after which the next page begins.
  const [after, setAfter] = React.useState<string | null>(null);
  const [status, setStatus] = React.useState<"loading" | "more" | "all" | "failed">("loading");

  React.useEffect(() => {
    let current = true;
    const params = new URLSearchParams();
    if (which.state) params.set("state", which.state);
    if (which.payout) params.set("payout", which.payout);
    if (after) params.set("before", after);
    setStatus("loading");
    browserApi()
      .get<EarningBuildsPage>(`/api/v1/provide/earnings/builds?${params.toString()}`)
      .then((page) => {
        if (!current) return;
        // A phone that runs moves to the top each time it earns, so a build can come twice.
        const came = new Set(page.builds.map((b) => b.build_id));
        setRows((old) =>
          after ? [...old.filter((b) => !came.has(b.build_id)), ...page.builds] : page.builds,
        );
        setStatus(page.more ? "more" : "all");
      })
      .catch(() => {
        if (current) setStatus("failed");
      });
    return () => {
      current = false;
    };
  }, [which, after]);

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
          <li key={b.build_id} className="flex flex-wrap items-center gap-x-4 gap-y-1 p-3 text-sm">
            <span className="w-28">{day(b.closed_at)}</span>
            <span className="w-28 font-mono">{formatLedgerGrid(b.amount)}</span>
            <span>
              {b.minutes} minute{b.minutes === 1 ? "" : "s"}
            </span>
            <span className="font-mono text-muted-foreground" title={b.build_id}>
              {truncateMiddle(b.build_id, 8, 4)}
            </span>
            <span className="sm:ml-auto">
              {b.running ? "Still running. " : null}
              {b.state === "paid" && b.signature && network ? (
                <Transaction signature={b.signature} network={network} />
              ) : (
                stateOf(b)
              )}
            </span>
          </li>
        ))}
        {rows.length === 0 || status === "failed" ? (
          <li className="p-4 text-sm text-muted-foreground">
            {status === "loading"
              ? "Loading…"
              : status === "failed"
                ? "The server did not answer."
                : "Nothing here."}
          </li>
        ) : null}
      </ul>
      {status === "more" ? (
        <Button
          variant="outline"
          className="mt-3"
          onClick={() => setAfter(rows[rows.length - 1].build_id)}
        >
          Show older builds
        </Button>
      ) : null}
    </section>
  );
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

function stateOf(b: EarningBuild): string {
  switch (b.state) {
    case "waiting":
      return `Can be paid out from ${formatMoment(b.payable_from)}`;
    case "payable":
      return "Can be paid out";
    case "in_payout":
      return "On its way";
    case "paid":
      return "Paid";
    case "held":
      return "Held back while an account is looked at";
    case "refunded":
      return "Refunded to the customer";
    case "own":
      return "Your own build, earns nothing";
    case "several":
      return b.paid === "0" ? "Nothing paid yet" : `${formatLedgerGrid(b.paid)} paid so far`;
    default:
      return "Being checked";
  }
}

function nextOn(sums: OwnerEarnings | null): string | undefined {
  return sums?.next_payable_at ? `the next from ${formatMoment(sums.next_payable_at)}` : undefined;
}

/** "10 minutes", "24 hours". */
function spell(seconds: number): string {
  const [n, unit] =
    seconds % 3600 === 0 ? [seconds / 3600, "hour"] : [Math.ceil(seconds / 60), "minute"];
  return n === 1 ? unit : `${n} ${unit}s`;
}

function day(iso: string): string {
  return new Date(iso).toLocaleDateString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
  });
}
