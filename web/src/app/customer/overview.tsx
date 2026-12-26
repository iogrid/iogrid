"use client";

import * as React from "react";
import Link from "next/link";
import { StatsCard } from "@/components/dashboard/stats-card";
import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { browserApi } from "@/lib/api";
import { formatBytes, formatMinutes, formatMoney } from "@/lib/format";
import { WorkloadTypeNames, protoEnumName } from "@/lib/proto-enum";
import type { ListUsageResponse } from "@/lib/types";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { Start } from "./start";

/**
 * What a customer comes for first (his phones and his tokens), then what he used
 * this month.
 *
 * The workspace comes from the server (`useWorkspace`), which makes one for a
 * person who has none (#232).
 */
export function CustomerOverview() {
  const { id: wsId, error: wsError } = useWorkspace();
  const [usage, setUsage] = React.useState<ListUsageResponse | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [failed, setFailed] = React.useState(false);

  React.useEffect(() => {
    if (!wsId) return;
    const end = new Date();
    const start = new Date(end.getFullYear(), end.getMonth(), 1);
    const qs = new URLSearchParams({
      workspace_id: wsId,
      start: start.toISOString(),
      end: end.toISOString(),
    });
    browserApi()
      .get<ListUsageResponse>(`/api/v1/customer/usage?${qs.toString()}`)
      .then(setUsage)
      .catch(() => setFailed(true))
      .finally(() => setLoading(false));
  }, [wsId]);

  if (!wsId) return <WorkspaceNotice error={wsError} />;
  const rows = usage?.rows ?? [];
  const totalCostMicros = rows.reduce(
    (acc, r) => acc + Number(r.costMicros || 0),
    0,
  );
  const totalBytes = rows.reduce((acc, r) => acc + Number(r.bytes || 0), 0);
  const totalMinutes = rows.reduce(
    (acc, r) => acc + Number(r.buildMinutes || 0),
    0,
  );
  // gateway-bff serialises Connect-Go proto structs with encoding/json,
  // so r.workloadType arrives as a numeric tag. Canonicalise to the
  // SCREAMING_SNAKE_CASE name once so the aggregation key + downstream
  // label switch stay consistent. See #314.
  const byType = new Map<
    string,
    { bytes: number; minutes: number; cost: number }
  >();
  for (const r of rows) {
    const key =
      protoEnumName(r.workloadType, WorkloadTypeNames) ??
      "WORKLOAD_TYPE_UNSPECIFIED";
    const cur = byType.get(key) ?? { bytes: 0, minutes: 0, cost: 0 };
    cur.bytes += Number(r.bytes || 0);
    cur.minutes += Number(r.buildMinutes || 0);
    cur.cost += Number(r.costMicros || 0);
    byType.set(key, cur);
  }

  return (
    <div className="space-y-6" data-testid="customer-dashboard">
      <Start workspace={wsId} />
      <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
        <StatsCard
          label="Minutes this month"
          value={formatMinutes(totalMinutes)}
          hint="Phones in the browser and builds. What they cost stands in your wallet."
        />
        {totalCostMicros > 0 ? (
          <StatsCard
            label="Cost of data this month"
            value={formatMoney(totalCostMicros / 1_000_000, "USD")}
            hint={new Date().toLocaleString(undefined, { month: "long", year: "numeric" })}
          />
        ) : null}
        {totalBytes > 0 ? <StatsCard label="Data this month" value={formatBytes(totalBytes)} hint="What went through home connections." /> : null}
      </div>

      <section>
        <h2 className="text-lg font-semibold">What you used this month</h2>
        <ul className="mt-3 divide-y divide-border rounded-md border border-border dark:divide-border dark:border-border">
          {byType.size === 0 ? (
            <li className="p-4 text-sm text-muted-foreground">
              {loading
                ? "Loading…"
                : failed
                  ? "This cannot be read right now. Your tokens are not touched by that. Please load the page again in a minute."
                  : "Nothing yet this month."}
            </li>
          ) : (
            Array.from(byType.entries()).map(([k, v]) => (
              <li
                key={k}
                className="flex items-center justify-between p-3 text-sm"
              >
                <span>{workloadLabel(k)}</span>
                <span className="font-mono">
                  {v.minutes > 0
                    ? formatMinutes(v.minutes)
                    : `${formatBytes(v.bytes)} · ${formatMoney(v.cost / 1_000_000)}`}
                </span>
              </li>
            ))
          )}
        </ul>
      </section>

      <section className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <QuickLink
          href="/customer/phones"
          label="My phones"
          description="Open, pause, and make a new one"
        />
        <QuickLink
          href="/customer/usage"
          label="Usage"
          description="Minutes and data, day by day"
        />
        <QuickLink
          href="/customer/billing"
          label="Wallet"
          description="Your tokens, what came in and went out, and buying more"
        />
      </section>
    </div>
  );
}

function QuickLink({
  href,
  label,
  description,
}: {
  href: string;
  label: string;
  description: string;
}) {
  const link = useWorkspaceLink();
  return (
    <Link
      href={link(href)}
      className="rounded-md border border-border bg-card p-4 transition-colors hover:border-foreground/40 dark:border-border"
    >
      <p className="text-sm font-medium">{label}</p>
      <p className="mt-0.5 text-xs text-muted-foreground">{description}</p>
    </Link>
  );
}

function workloadLabel(k: string): string {
  switch (k) {
    case "WORKLOAD_TYPE_BANDWIDTH":
      return "Residential proxy";
    case "WORKLOAD_TYPE_DOCKER":
      return "Containers";
    case "WORKLOAD_TYPE_GPU":
      return "GPU";
    case "WORKLOAD_TYPE_IOS_BUILD":
      return "iPhones and iPhone builds";
    case "WORKLOAD_TYPE_ANDROID_BUILD":
      return "Android phones and Android builds";
    default:
      return k;
  }
}
