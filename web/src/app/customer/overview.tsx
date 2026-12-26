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

/**
 * Customer overview pulls aggregate usage from the BFF and renders the
 * spend headline + bytes-by-workload chart.
 *
 * The workspace comes from the server (`useWorkspace`), which makes one for a
 * person who has none (#232).
 */
export function CustomerOverview() {
  const { id: wsId, error: wsError } = useWorkspace();
  const [usage, setUsage] = React.useState<ListUsageResponse | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [err, setErr] = React.useState<string | null>(null);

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
      .catch((e) => setErr((e as Error).message))
      .finally(() => setLoading(false));
  }, [wsId]);

  if (!wsId) return <WorkspaceNotice error={wsError} />;
  if (loading) {
    return (
      <div className="rounded-md border border-border p-8 text-center text-sm text-muted-foreground dark:border-border">
        Loading workspace…
      </div>
    );
  }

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
      {err ? (
        <div className="rounded-md border border-warning/30 bg-warning/10 p-3 text-sm text-warning dark:border-warning/40 dark:bg-warning/15 dark:text-warning">
          Couldn&apos;t load usage: {err}
        </div>
      ) : null}
      <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
        <StatsCard
          label="Build minutes this month"
          value={formatMinutes(totalMinutes)}
          hint="Builds and phones in the browser. What they cost stands on the Billing page."
        />
        {totalCostMicros > 0 ? (
          <StatsCard
            label="Spend this month, without builds"
            value={formatMoney(totalCostMicros / 1_000_000, "USD")}
            hint={new Date().toLocaleString(undefined, { month: "long", year: "numeric" })}
          />
        ) : null}
        <StatsCard
          label="Bytes transferred"
          value={formatBytes(totalBytes)}
          hint="Across all workloads"
        />
        <StatsCard
          label="Workload types"
          value={byType.size}
          hint="Active categories"
        />
      </div>

      <section>
        <h2 className="text-lg font-semibold">Usage by workload type</h2>
        <ul className="mt-3 divide-y divide-border rounded-md border border-border dark:divide-border dark:border-border">
          {byType.size === 0 ? (
            <li className="p-4 text-sm text-muted-foreground">
              No usage yet. Submit your first workload through the API or
              the workloads tab.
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
          href="/customer/api-keys"
          label="API keys"
          description="Create and revoke"
        />
        <QuickLink
          href="/customer/workloads"
          label="Workloads"
          description="Live status feed"
        />
        <QuickLink
          href="/customer/billing"
          label="Billing"
          description="Your tokens, what you used, and buying more"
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
      return "Bandwidth (residential)";
    case "WORKLOAD_TYPE_DOCKER":
      return "Docker container";
    case "WORKLOAD_TYPE_GPU":
      return "GPU compute";
    case "WORKLOAD_TYPE_IOS_BUILD":
      return "iOS build";
    case "WORKLOAD_TYPE_ANDROID_BUILD":
      return "Android build";
    default:
      return k;
  }
}
