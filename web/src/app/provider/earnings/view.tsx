"use client";

import * as React from "react";
import { toast } from "sonner";
import { StatsCard } from "@/components/dashboard/stats-card";
import {
  ProviderEmptyState,
  PROVIDER_EMPTY_EARNINGS_SUBTITLE,
} from "@/components/dashboard/provider-empty-state";
import { browserApi } from "@/lib/api";
import { formatMoneyProto } from "@/lib/format";
import { useProviderOwnership } from "@/lib/use-provider-ownership";
import { cn } from "@/lib/utils";
import type {
  BillingEarningsSummary,
  BillingGetEarningsSummaryResponse,
  EarningsSummary,
  GetEarningsSummaryResponse,
} from "@/lib/types";

const PERIODS = [
  { days: 14, label: "Last 14 days" },
  { days: 56, label: "Last 8 weeks" },
  { days: 365, label: "Last 12 months" },
];

/**
 * What the server has recorded for a provider. It gives one sum per period and
 * no days, so there is no chart. A number that did not arrive is a dash.
 */
export function EarningsView() {
  // null while it loads: ask at once, and not a second time when it says yes.
  const hasNoMachine = useProviderOwnership().hasProvider === false;
  const [days, setDays] = React.useState(PERIODS[0].days);
  // All jobs so far, from billing-svc (#324).
  const [total, setTotal] = React.useState<BillingEarningsSummary | null>(null);
  // One period by kind of work, from providers-svc.
  const [period, setPeriod] = React.useState<EarningsSummary | null>(null);
  const [loading, setLoading] = React.useState(true);

  React.useEffect(() => {
    if (hasNoMachine) return;
    browserApi()
      .get<BillingGetEarningsSummaryResponse>("/api/v1/provide/earnings/summary")
      .then((res) => setTotal(res.summary ?? {}))
      .catch((err) => {
        toast.error(`Failed to load earnings summary: ${err.message}`);
      });
  }, [hasNoMachine]);

  React.useEffect(() => {
    // Without a machine there is nothing to ask for (#313).
    if (hasNoMachine) return;
    let current = true;
    const end = new Date();
    const start = new Date(end.getTime() - days * 86400_000);
    const params = new URLSearchParams({
      start: start.toISOString(),
      end: end.toISOString(),
    });
    setLoading(true);
    setPeriod(null);
    browserApi()
      .get<GetEarningsSummaryResponse>(`/api/v1/provide/earnings?${params.toString()}`)
      .then((res) => {
        if (current) setPeriod(res.summary ?? {});
      })
      .catch((err) => {
        if (current) toast.error(`Failed to load earnings: ${err.message}`);
      })
      .finally(() => {
        if (current) setLoading(false);
      });
    return () => {
      current = false;
    };
  }, [days, hasNoMachine]);

  if (hasNoMachine) {
    return <ProviderEmptyState subtitle={PROVIDER_EMPTY_EARNINGS_SUBTITLE} />;
  }

  const breakdown = Object.entries(period?.byWorkloadType ?? {});
  const paidBuilds = Number(total?.settledBuilds ?? 0);

  return (
    <div className="space-y-6">
      <div className="rounded-md border border-border bg-muted p-4 text-sm">
        <p className="font-medium">Paying out is not open yet.</p>
        <p className="mt-1 text-muted-foreground">
          Your share of each job is recorded here, in $GRID on a test network,
          without value. In $GRID, cash, a free VPN or a donation: all of these
          are planned.
        </p>
      </div>

      <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4">
        <StatsCard
          label="Recorded so far"
          value={total ? formatMoneyProto(total.totalEarned) : "—"}
          hint={jobs(total)}
        />
        <StatsCard
          label="Last 30 days"
          value={total ? formatMoneyProto(total.last30d ?? total.last30D) : "—"}
        />
        <StatsCard
          label="Recorded, not paid out"
          value={total ? formatMoneyProto(total.pendingPayout) : "—"}
        />
        {paidBuilds > 0 ? (
          <StatsCard
            label="Sent in earlier tests"
            value={formatMoneyProto(total?.settledGrid)}
            hint={`Test tokens for ${paidBuilds} build${paidBuilds === 1 ? "" : "s"}`}
          />
        ) : null}
      </div>

      <section>
        <h2 className="text-lg font-semibold">By kind of work</h2>
        <div role="tablist" aria-label="Period" className="mt-3 flex flex-wrap gap-1">
          {PERIODS.map((p) => (
            <button
              key={p.days}
              type="button"
              role="tab"
              aria-selected={days === p.days}
              onClick={() => setDays(p.days)}
              className={cn(
                "rounded-full px-3 py-1 text-xs font-medium",
                days === p.days
                  ? "bg-foreground text-background dark:bg-foreground dark:text-background"
                  : "bg-muted text-foreground hover:bg-muted dark:bg-muted dark:text-muted-foreground",
              )}
            >
              {p.label}
            </button>
          ))}
        </div>
        <ul className="mt-3 divide-y divide-border rounded-md border border-border dark:divide-border dark:border-border">
          {breakdown.length === 0 ? (
            <li className="p-4 text-sm text-muted-foreground">
              {loading
                ? "Loading…"
                : period
                  ? "Nothing recorded for this period."
                  : "The server did not answer."}
            </li>
          ) : (
            breakdown.map(([k, v]) => (
              <li key={k} className="flex items-center justify-between p-3 text-sm">
                <span>{workloadLabel(k)}</span>
                <span className="font-mono">{formatMoneyProto(v)}</span>
              </li>
            ))
          )}
        </ul>
      </section>
    </div>
  );
}

function workloadLabel(k: string): string {
  const map: Record<string, string> = {
    WORKLOAD_TYPE_BANDWIDTH: "Bandwidth",
    WORKLOAD_TYPE_DOCKER: "Docker",
    WORKLOAD_TYPE_GPU: "GPU",
    WORKLOAD_TYPE_IOS_BUILD: "iOS build",
    WORKLOAD_TYPE_ANDROID_BUILD: "Android build",
    bandwidth: "Bandwidth",
    docker: "Docker",
    gpu: "GPU",
    ios_build: "iOS build",
    android_build: "Android build",
  };
  return map[k] ?? k;
}

function jobs(total: BillingEarningsSummary | null): string | undefined {
  if (!total) return undefined;
  const n = Number(total.lifetimeWorkloads ?? 0);
  return n > 0 ? `${n} job${n === 1 ? "" : "s"}` : "No jobs yet";
}
