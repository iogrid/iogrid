"use client";

import * as React from "react";
import Link from "next/link";
import { PairedMachinesCard } from "@/components/dashboard/paired-machines-card";
import { StatsCard } from "@/components/dashboard/stats-card";
import {
  ProviderEmptyState,
  PROVIDER_EMPTY_OVERVIEW_SUBTITLE,
} from "@/components/dashboard/provider-empty-state";
import { Button } from "@/components/ui/button";
import { browserApi } from "@/lib/api";
import { buildsSince, countOf, earnedSince } from "@/lib/earnings";
import { NOTHING_RUNS, notBooked, runningNow } from "@/lib/running";
import { useFresh, useWhileSeen } from "@/lib/use-while-seen";
import { formatLedgerGrid, formatMoment } from "@/lib/format";
import { WHEN_YOU_EARN, whyNothing, type WhyNothing } from "@/lib/why-nothing";
import type {
  EarningBuild,
  GetCurrentStateResponse,
  OwnerEarnings,
  OwnerWallet,
  ProviderDashboard,
  RunningNow,
} from "@/lib/types";

const DASHBOARD = "/api/v1/provide/dashboard";

type States = Record<string, GetCurrentStateResponse | null | undefined>;

/** The dashboard has the state of the first machine; each other one is asked for. */
async function loadMachines(): Promise<{ dash: ProviderDashboard; states: States }> {
  const dash = await browserApi().get<ProviderDashboard>(DASHBOARD);
  const [first, ...others] = (dash.providers ?? []).map((p) => p.id?.value ?? "");
  const states: States = { [first]: dash.state };
  await Promise.all(
    others.map(async (id) => {
      const one = await browserApi()
        .get<ProviderDashboard>(`${DASHBOARD}?provider_id=${encodeURIComponent(id)}`)
        .catch(() => null);
      states[id] = one?.state;
    }),
  );
  return { dash, states };
}

/** `switches`: see programHasSwitches(). */
export function ProvideOverview({ switches = false }: { switches?: boolean }) {
  const [machines, setMachines] = React.useState<Awaited<ReturnType<typeof loadMachines>> | null>(null);
  const [err, setErr] = React.useState<string | null>(null);
  const [changes, changed] = React.useReducer((n: number) => n + 1, 0);

  React.useEffect(() => {
    let cancelled = false;
    let timerId: ReturnType<typeof setInterval> | null = null;
    const load = async () => {
      try {
        const res = await loadMachines();
        if (cancelled) return;
        setMachines(res);
        // Without a machine the page stays as it is until it is opened again (#313).
        if (res.dash.has_provider === false && timerId !== null) {
          clearInterval(timerId);
          timerId = null;
        }
      } catch (e) {
        if (!cancelled) setErr((e as Error).message);
      }
    };
    void load();
    timerId = setInterval(load, 15_000); // live-update every 15s
    return () => {
      cancelled = true;
      if (timerId !== null) clearInterval(timerId);
    };
  }, [changes]);

  if (!machines) {
    return err ? (
      <div role="alert" className="rounded-md border border-destructive/30 bg-destructive/10 p-4 text-sm">
        This page could not be loaded: {err}. It tries again by itself.
      </div>
    ) : (
      <div className="rounded-md border border-border p-8 text-center text-sm text-muted-foreground">
        Loading…
      </div>
    );
  }
  if (machines.dash.has_provider === false) {
    return <ProviderEmptyState subtitle={PROVIDER_EMPTY_OVERVIEW_SUBTITLE} />;
  }
  // The same list each time while nothing runs: then the ledger is not asked more often.
  const running = machines.dash.running?.length ? machines.dash.running : NOTHING_RUNS;
  return (
    <div className="space-y-6">
      <Money
        running={running}
        whyNot={(today) => whyNothing(machines.dash.providers ?? [], machines.states, machines.dash.macs, today, running)}
      >
        <PairedMachinesCard
          providers={machines.dash.providers}
          states={machines.states}
          macs={machines.dash.macs}
          programs={machines.dash.programs}
          running={running}
          onChange={changed}
          switches={switches}
        />
      </Money>
    </div>
  );
}

/**
 * What the ledger has for the owner (ADR 0009), the same calls as /provider/earnings: his
 * sums and his next step, then the machines, then what ran last. A number that did not
 * arrive is a dash.
 */
function Money({
  running,
  whyNot,
  children,
}: {
  running: RunningNow[];
  /** Why nothing was earned with what ran today. */
  whyNot: (today: EarningBuild[]) => WhyNothing | undefined;
  children: React.ReactNode;
}) {
  const { value: sums } = useFresh<OwnerEarnings>("/api/v1/provide/earnings");
  const { value: wallet } = useFresh<OwnerWallet>("/api/v1/provide/earnings/wallet");
  // `running` is what ran just before the ledger was asked for these builds. So one that has ended
  // since is in the ledger when it goes from there, and the sum does not jump back.
  const [today, setToday] = React.useState<{
    midnight: number;
    builds: EarningBuild[];
    running: RunningNow[];
  } | null>(null);
  const turn = React.useRef(0);
  const [failed, setFailed] = React.useState(false);
  useWhileSeen(
    React.useCallback(() => {
      const midnight = new Date().setHours(0, 0, 0, 0); // of the day it is now: the page may stay open
      const mine = ++turn.current;
      buildsSince(midnight).then(
        (builds) => {
          if (mine !== turn.current) return;
          setToday({ midnight, builds, running });
          setFailed(false);
        },
        () => {
          if (mine === turn.current) setFailed(true);
        },
      );
    }, [running]),
  );

  const known = today?.builds;
  const soFar = today && sums ? notBooked(today.running, sums.share, today.builds) : 0;
  const line = runningNow(running, sums?.share);
  const earned = today ? Number(earnedSince(today.builds, today.midnight)) + soFar : null;
  // With what is not booked yet, as today's sum. The two come from two calls: never less than today.
  const inAll = sums ? Math.max(Number(sums.earned.amount) + soFar, earned ?? 0) : 0;
  // A phone of a customer that runs has earned, or does so any moment.
  const nothing =
    today && earned === 0 && running.every((r) => r.own)
      ? whyNot(today.builds.filter((b) => Date.parse(b.closed_at) > today.midnight))
      : undefined;
  const unpaid = sums
    ? String(Number(sums.earned.amount) - Number(sums.paid.amount) - Number(sums.credited?.amount ?? "0"))
    : null;
  const intoBalance = sums?.goes_to === "balance";

  return (
    <>
      {line ? <p className="rounded-md border border-border p-4 text-sm font-medium">{line}</p> : null}

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <StatsCard
          label={soFar > 0 ? "Earned today, so far" : "Earned today"}
          value={
            earned === null ? "—" : formatLedgerGrid(String(earned))
          }
          hint={
            today
              ? countOf(ranToday(today)) +
                (soFar > 0 ? `, ${formatLedgerGrid(String(soFar))} of it not booked yet` : "")
              : undefined
          }
        />
        <StatsCard
          label="Earned in all"
          value={sums ? formatLedgerGrid(String(inAll)) : "—"}
          hint={
            sums
              ? countOf(sums.earned.builds) +
                (soFar > 0 ? `, and ${formatLedgerGrid(String(soFar))} not booked yet` : "")
              : undefined
          }
        />
        <StatsCard
          label="Not paid out yet"
          value={unpaid ? formatLedgerGrid(unpaid) : "—"}
          hint={!sums ? undefined : waitsFor(sums)}
        />
        <StatsCard
          label="Paid out"
          value={sums ? formatLedgerGrid(sums.paid.amount) : "—"}
          hint={sums ? countOf(sums.paid.builds) : undefined}
        />
      </div>

      <section className="space-y-3 text-sm">
        {nothing ? (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border-strong bg-muted p-4">
            <p className="min-w-0 max-w-2xl break-words">
              <span className="font-medium">Nothing earned today.</span> {nothing.why}
            </p>
            {nothing.step === "add" ? (
              <Button asChild>
                <Link href="/onboard">Add a machine</Link>
              </Button>
            ) : null}
          </div>
        ) : null}
        <p className="text-muted-foreground">{WHEN_YOU_EARN}</p>
      </section>

      {/* One next step: a wallet is it only when a Mac can earn, or when money waits for one. What goes
          into his balance needs none. */}
      {wallet && !wallet.wallet && !intoBalance && !(nothing?.step && Number(unpaid) === 0) ? (
        <section className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border-strong bg-muted p-4 text-sm">
          <p>
            <span className="font-medium">Your next step: connect a wallet.</span>{" "}
            Without one, nothing can be paid out to you.
          </p>
          <Button asChild>
            <Link href="/provider/earnings#wallet">Connect a wallet</Link>
          </Button>
        </section>
      ) : null}

      {children}

      <section>
        <div className="flex flex-wrap items-center justify-between gap-x-4">
          <h2 className="text-lg font-semibold">What ran last</h2>
          <Link href="/provider/earnings" className="py-2 text-sm underline">
            All builds and phones
          </Link>
        </div>
        <ul className="mt-2 divide-y divide-border rounded-md border border-border text-sm">
          {known?.slice(0, 5).map((b) => (
            <li
              key={b.build_id}
              data-testid="latest-build"
              className="flex flex-wrap items-baseline justify-between gap-x-4 p-3"
            >
              <span>
                {b.running ? "Phone, still running," : "Build or phone,"} {b.minutes} minute
                {b.minutes === 1 ? "" : "s"}
                {b.running ? " booked" : ""}
                <span className="block text-xs text-muted-foreground">
                  {formatMoment(b.closed_at)}
                </span>
              </span>
              <span>{earnedBy(b)}</span>
            </li>
          ))}
          {known?.length ? null : (
            <li className="p-4 text-muted-foreground">
              {!known
                ? failed
                  ? "The server did not answer. It is asked again by itself."
                  : "Loading…"
                : "Nothing yet. Each build or phone that a customer pays for is listed here, with what you earned."}
            </li>
          )}
        </ul>
      </section>
    </>
  );
}

/** How many ran today, one that runs and is booked in part only once. */
function ranToday({ midnight, builds, running }: { midnight: number; builds: EarningBuild[]; running: RunningNow[] }) {
  const booked = builds.filter((b) => Date.parse(b.closed_at) > midnight);
  return new Set([...booked, ...running].map((b) => b.build_id)).size;
}

function waitsFor(sums: OwnerEarnings): string {
  if (sums.stopped) return "Payouts to you are stopped while we look at your account.";
  if (sums.goes_to === "balance") return "It goes into your balance by itself, after a while.";
  return sums.paying_out
    ? "It is paid to your wallet by itself."
    : "Paying out is not open yet. It is kept for you.";
}

function earnedBy(b: EarningBuild): string {
  if (b.state === "refunded") return "Refunded to the customer";
  if (b.state === "own") return "Your own order, earns nothing";
  return `+${formatLedgerGrid(b.amount)}`;
}
