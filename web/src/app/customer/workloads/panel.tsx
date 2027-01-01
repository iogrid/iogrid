"use client";

import * as React from "react";
import { toast } from "sonner";
import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { browserApi } from "@/lib/api";
import { CATEGORIES } from "@/lib/categories";
import { formatRelativeTime } from "@/lib/format";
import type { UUIDValue, WorkloadType } from "@/lib/types";
import { useWorkspace } from "@/lib/use-workspace";

interface RecentRow {
  id: string;
  type: WorkloadType;
  destination?: string;
  status: string;
  submittedAt: string;
}

/** For the list of what ran; the form sends a request through a home and nothing else. */
const TYPE_LABELS: Record<string, string> = {
  WORKLOAD_TYPE_BANDWIDTH: "An address through a home",
  WORKLOAD_TYPE_DOCKER: "A program on a computer",
  WORKLOAD_TYPE_GPU: "An AI model",
  WORKLOAD_TYPE_IOS_BUILD: "An app for iPhone",
  WORKLOAD_TYPE_ANDROID_BUILD: "An app for Android",
};

/** As workloads-svc names them (internal/store/store.go). */
const STATES: Record<string, string> = {
  queued: "Waits",
  dispatched: "On its way",
  running: "Runs",
  succeeded: "Done",
  failed: "Did not work",
  timed_out: "Took too long",
  cancelled: "Stopped",
  rejected: "Refused",
};
const stateOf = (status: string) => STATES[status.toLowerCase()] ?? status;

const TYPES = Object.keys(TYPE_LABELS) as WorkloadType[];

export function WorkloadsPanel() {
  const [destination, setDestination] = React.useState("");
  const [category, setCategory] = React.useState(CATEGORIES[0]![0]);
  const [submitting, setSubmitting] = React.useState(false);
  const [missing, setMissing] = React.useState(false);
  const [recent, setRecent] = React.useState<RecentRow[]>([]);
  const [filter, setFilter] = React.useState<string>("all");
  const { id: wsId, error: wsError } = useWorkspace();

  // Server-backed dispatch list (#677): before this, `recent` was purely
  // browser-local state, so a customer's workloads vanished on refresh or
  // another device. Same wsId + refresh pattern as the api-keys panel.
  const refresh = React.useCallback(async () => {
    if (!wsId) return;
    try {
      const res = await browserApi().get<{
        workloads?: { id: string; type: string; status: string; submittedAt?: string }[];
      }>(`/api/v1/customer/workloads?workspace_id=${wsId}`);
      setRecent(
        (res.workloads ?? []).map((w) => ({
          id: w.id,
          type: w.type as WorkloadType,
          status: w.status || "queued",
          submittedAt: w.submittedAt ?? "",
        })),
      );
    } catch {
      // Keep whatever is shown; the optimistic local rows still render.
    }
  }, [wsId]);

  React.useEffect(() => {
    void refresh();
  }, [refresh]);

  const onSubmit = async () => {
    setMissing(!destination.trim());
    if (!destination.trim()) return document.getElementById("destination")?.focus();
    setSubmitting(true);
    try {
      // The Workload proto requires exactly ONE typed payload (oneof
      // bandwidth|docker|gpu|ios_build). The previous flat
      // {type, category, destination} shape never matched the contract —
      // protojson silently dropped the unknown fields and workloads-svc
      // rejected the empty oneof ("exactly one of ... must be set"), so
      // every UI submission failed (#683, layer 2). It is always bandwidth:
      // nothing else can be ordered (content/products.ts), and workloads-svc
      // refuses containers and GPU jobs.
      const type: WorkloadType = "WORKLOAD_TYPE_BANDWIDTH";
      const to = destination.trim();
      const url = /^https?:\/\//.test(to) ? to : `https://${to}`;
      const payload = { bandwidth: { targetUrl: url, category } };
      const res = await browserApi().post<{ workloadId?: UUIDValue }>(
        "/api/v1/customer/workloads",
        {
          workload: {
            type,
            // Stamp the workspace so the workload lands in (and lists from)
            // this workspace — the live probe showed it persisting with an
            // empty workspaceId otherwise, invisible to the filtered list.
            workspaceId: { value: wsId },
            ...payload,
          },
        },
      );
      const id = res.workloadId?.value ?? "(pending)";
      setRecent((r) =>
        [
          {
            id,
            type,
            destination,
            status: "queued",
            submittedAt: new Date().toISOString(),
          },
          ...r,
        ].slice(0, 50),
      );
      toast.success("Your request is on its way.");
      setDestination("");
      // Pull the server-backed list so the optimistic row is replaced by
      // the canonical record (#677).
      void refresh();
    } catch (e) {
      toast.error(`Your request was not sent: ${(e as Error).message}`);
    } finally {
      setSubmitting(false);
    }
  };

  const filtered =
    filter === "all" ? recent : recent.filter((r) => r.type === filter);

  if (!wsId) return <WorkspaceNotice error={wsError} />;

  return (
    <div className="space-y-6">
      <section className="rounded-md border border-border bg-card p-4 dark:border-border">
        <h2 className="text-sm font-medium">Send a request through a home connection</h2>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void onSubmit();
          }}
          className="mt-3 grid grid-cols-1 gap-3 md:grid-cols-2"
        >
          <label className="text-sm">
            <span className="block text-xs font-medium text-muted-foreground dark:text-muted-foreground">
              What is it for?
            </span>
            <select
              value={category}
              onChange={(e) => setCategory(e.target.value)}
              className="mt-1 h-10 w-full rounded-md border border-border-strong bg-transparent px-3 text-sm"
            >
              {CATEGORIES.map(([slug, words]) => (
                <option key={slug} value={slug}>
                  {words}
                </option>
              ))}
            </select>
          </label>
          <label className="text-sm">
            <span className="block text-xs font-medium text-muted-foreground dark:text-muted-foreground">
              Address to open
            </span>
            <Input
              id="destination"
              type="text"
              value={destination}
              onChange={(e) => {
                setDestination(e.target.value);
                setMissing(false);
              }}
              placeholder="api.example.com"
              aria-invalid={missing}
              aria-describedby={missing ? "destination-missing" : undefined}
              className="mt-1"
            />
            {missing ? (
              <span id="destination-missing" role="alert" className="mt-1 block text-sm text-destructive">
                Write the address that you want to open, like api.example.com.
              </span>
            ) : null}
          </label>
          <div className="md:col-span-2">
            <Button type="submit" disabled={submitting}>
              {submitting ? "Sending…" : "Send the request"}
            </Button>
          </div>
        </form>
      </section>

      <section>
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-medium">What ran last</h2>
          <select
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            aria-label="Show only"
            className="h-8 rounded-md border border-border-strong bg-transparent px-2 text-xs dark:border-border-strong"
          >
            <option value="all">All of it</option>
            {TYPES.map((t) => (
              <option key={t} value={t}>
                {TYPE_LABELS[t]}
              </option>
            ))}
          </select>
        </div>
        <ul className="mt-3 divide-y divide-border rounded-md border border-border dark:divide-border dark:border-border">
          {filtered.length === 0 ? (
            <li className="p-4 text-sm text-muted-foreground">
              Nothing yet. What you start here, or with an API key, stands in
              this list.
            </li>
          ) : (
            filtered.map((r) => (
              <li key={r.id} className="flex items-center justify-between p-3 text-sm">
                <div className="min-w-0 flex-1">
                  <p className="font-medium">{TYPE_LABELS[r.type] ?? r.type}</p>
                  {r.destination ? (
                    <p className="text-xs text-muted-foreground">
                      → <span className="font-mono">{r.destination}</span>
                    </p>
                  ) : null}
                </div>
                <div className="text-right">
                  <p className="text-xs font-medium text-muted-foreground dark:text-muted-foreground">
                    {stateOf(r.status)}
                  </p>
                  <p className="text-xs text-muted-foreground">
                    {formatRelativeTime(r.submittedAt)}
                  </p>
                </div>
              </li>
            ))
          )}
        </ul>
      </section>
    </div>
  );
}
