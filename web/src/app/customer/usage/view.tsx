"use client";

import * as React from "react";
import { toast } from "sonner";
import { Days } from "@/components/dashboard/days";
import { StatsCard } from "@/components/dashboard/stats-card";
import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { browserApi } from "@/lib/api";
import { formatBytes, formatMinutes, formatMoney } from "@/lib/format";
import { WorkloadTypeNames, protoEnumName } from "@/lib/proto-enum";
import type { ListUsageResponse, UsageRow } from "@/lib/types";
import { useWorkspace } from "@/lib/use-workspace";

type WorkloadTypeName =
  | "WORKLOAD_TYPE_BANDWIDTH"
  | "WORKLOAD_TYPE_DOCKER"
  | "WORKLOAD_TYPE_GPU"
  | "WORKLOAD_TYPE_IOS_BUILD"
  | "WORKLOAD_TYPE_ANDROID_BUILD";

export function UsageView() {
  const { id: wsId, error: wsError } = useWorkspace();
  const [rows, setRows] = React.useState<UsageRow[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [selectedType, setSelectedType] = React.useState<
    WorkloadTypeName | "all"
  >("all");

  React.useEffect(() => {
    if (!wsId) return;
    const end = new Date();
    const start = new Date(end.getTime() - 30 * 86400_000);
    const qs = new URLSearchParams({
      workspace_id: wsId,
      start: start.toISOString(),
      end: end.toISOString(),
    });
    browserApi()
      .get<ListUsageResponse>(`/api/v1/customer/usage?${qs.toString()}`)
      .then((r) => setRows(r.rows ?? []))
      .catch((e) => toast.error((e as Error).message))
      .finally(() => setLoading(false));
  }, [wsId]);

  if (!wsId) return <WorkspaceNotice error={wsError} />;

  // gateway-bff emits enum fields as numeric tags via encoding/json, so
  // canonicalise both sides of the compare to the proto's SCREAMING_SNAKE_CASE
  // form before filtering. See #314.
  const visible =
    selectedType === "all"
      ? rows
      : rows.filter(
          (r) => protoEnumName(r.workloadType, WorkloadTypeNames) === selectedType,
        );

  const totalBytes = visible.reduce((acc, r) => acc + Number(r.bytes || 0), 0);
  const totalMinutes = visible.reduce(
    (acc, r) => acc + Number(r.buildMinutes || 0),
    0,
  );
  const totalCost = visible.reduce(
    (acc, r) => acc + Number(r.costMicros || 0),
    0,
  );

  // Each day: minutes when there is no traffic to show, bytes otherwise.
  const inMinutes = totalBytes === 0 && totalMinutes > 0;
  const buckets = new Map<string, number>();
  for (const r of visible) {
    const key = r.bucketStart.slice(0, 10);
    const amount = Number((inMinutes ? r.buildMinutes : r.bytes) || 0);
    buckets.set(key, (buckets.get(key) ?? 0) + amount);
  }
  const days = Array.from(buckets, ([day, amount]) => ({ day, amount })).sort((a, b) => (a.day < b.day ? 1 : -1));

  return (
    <div className="space-y-6">
      <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
        <StatsCard
          label="Data (last 30 days)"
          value={formatBytes(totalBytes)}
        />
        <StatsCard
          label="Minutes (last 30 days)"
          value={formatMinutes(totalMinutes)}
          hint="Phones in the browser and builds. What they cost stands on the Billing page."
        />
        {totalCost > 0 ? (
          <StatsCard
            label="Cost of data (last 30 days)"
            value={formatMoney(totalCost / 1_000_000)}
          />
        ) : null}
      </div>

      <div className="flex items-center gap-2 text-sm">
        <label htmlFor="usage-type">Show:</label>
        <select
          id="usage-type"
          value={selectedType}
          onChange={(e) =>
            setSelectedType(e.target.value as WorkloadTypeName | "all")
          }
          className="h-8 rounded-md border border-border-strong bg-transparent px-2 text-sm dark:border-border-strong"
        >
          <option value="all">All</option>
          <option value="WORKLOAD_TYPE_BANDWIDTH">Residential proxy</option>
          <option value="WORKLOAD_TYPE_DOCKER">Containers</option>
          <option value="WORKLOAD_TYPE_GPU">GPU</option>
          <option value="WORKLOAD_TYPE_IOS_BUILD">iPhone</option>
          <option value="WORKLOAD_TYPE_ANDROID_BUILD">Android</option>
        </select>
      </div>

      {loading ? (
        <div className="rounded-md border border-border p-8 text-center text-sm text-muted-foreground dark:border-border">
          Loading…
        </div>
      ) : days.length === 0 ? (
        <div className="rounded-md border border-dashed border-border-strong p-8 text-center text-sm text-muted-foreground dark:border-border-strong">
          Nothing was used in the last 30 days.
        </div>
      ) : (
        <Days days={days} format={inMinutes ? formatMinutes : formatBytes} />
      )}
    </div>
  );
}
