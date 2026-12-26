"use client";

import * as React from "react";
import { useSSE } from "@/lib/sse";
import { AuditEventCard } from "@/components/dashboard/audit-event-card";
import {
  ProviderEmptyState,
  PROVIDER_EMPTY_AUDIT_SUBTITLE,
} from "@/components/dashboard/provider-empty-state";
import { Button } from "@/components/ui/button";
import { useProviderOwnership } from "@/lib/use-provider-ownership";
import { cn } from "@/lib/utils";
import type { AuditEvent } from "@/lib/types";

/** Range chip choices. Filtering happens client-side for simplicity. */
const FILTERS = [
  { key: "all", label: "All" },
  { key: "active", label: "Last 30 min" },
  { key: "24h", label: "Last 24h" },
  { key: "7d", label: "Last 7d" },
] as const;
type FilterKey = (typeof FILTERS)[number]["key"];

type FeedEvent = AuditEvent & { occurredAtMs: number };

const SSE_URL =
  process.env.NEXT_PUBLIC_GATEWAY_URL
    ? `${process.env.NEXT_PUBLIC_GATEWAY_URL.replace(/\/$/, "")}/api/v1/provide/audit/stream`
    : "/api/v1/provide/audit/stream";

export function AuditFeed() {
  const ownership = useProviderOwnership();
  const [paused, setPaused] = React.useState(false);
  const [filter, setFilter] = React.useState<FilterKey>("all");
  const [nowMs, setNowMs] = React.useState(Date.now());

  // Tick the relative timestamps once a second.
  React.useEffect(() => {
    const id = setInterval(() => setNowMs(Date.now()), 1000);
    return () => clearInterval(id);
  }, []);

  // Don't open the SSE EventSource until we've confirmed the caller
  // owns at least one provider. Without this, /provider/audit/stream
  // would 404 in a tight reconnect loop for the not-yet-paired cohort
  // (gateway-bff returns 404 with code=no_provider in that case).
  // We pass `paused` to useSSE so it never spawns the EventSource
  // until ownership resolves true (#313).
  const sseSuppressed = ownership.hasProvider !== true;
  const { events: liveEvents, status } = useSSE<FeedEvent>({
    url: SSE_URL,
    paused: paused || sseSuppressed,
    parse: (raw) => {
      try {
        const parsed = JSON.parse(raw) as AuditEvent;
        // KEEPALIVE frames carry no user-visible signal — the only
        // reason they exist is to flush headers on the upstream
        // Connect stream so this EventSource doesn't sit in
        // "Connecting" forever (#323). The gateway-bff already
        // filters these out, so this is defence-in-depth in case a
        // future change opts to pass them through. Returning null
        // makes useSSE drop the frame; the EventSource still fires
        // its own `open` event off the SSE `:open` comment so the
        // status pill flips to "Live".
        if (parsed && (parsed.kind === "EVENT_KIND_KEEPALIVE" || parsed.kind === 7)) {
          return null;
        }
        return withTime(parsed);
      } catch {
        return null;
      }
    },
  });

  const filtered = React.useMemo(() => {
    const cut = filterCutoff(filter, nowMs);
    const seen = new Set<string>();
    // The stream begins now; what was before came with the dashboard.
    return [...liveEvents, ...(ownership.recentEvents ?? []).map(withTime)]
      .filter((e) => {
        const id = e.id?.value;
        if (e.occurredAtMs < cut || (id && seen.has(id))) return false;
        if (id) seen.add(id);
        return true;
      })
      .sort((a, b) => b.occurredAtMs - a.occurredAtMs); // newest first
  }, [liveEvents, ownership.recentEvents, filter, nowMs]);

  // Gate on ownership BEFORE rendering the SSE controls (#313). The
  // feed is empty without a machine: show how to add one.
  if (ownership.hasProvider === false) {
    return <ProviderEmptyState subtitle={PROVIDER_EMPTY_AUDIT_SUBTITLE} />;
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div role="tablist" aria-label="Filter" className="flex flex-wrap gap-1">
          {FILTERS.map((f) => (
            <button
              key={f.key}
              type="button"
              role="tab"
              aria-selected={filter === f.key}
              onClick={() => setFilter(f.key)}
              className={cn(
                "rounded-full px-3 py-2 text-xs font-medium transition-colors sm:py-1",
                filter === f.key
                  ? "bg-foreground text-background dark:bg-foreground dark:text-background"
                  : "bg-muted text-foreground hover:bg-muted dark:bg-muted dark:text-muted-foreground dark:hover:bg-muted",
              )}
            >
              {f.label}
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill status={status} />
          <Button
            size="sm"
            variant="outline"
            onClick={() => setPaused((p) => !p)}
            aria-pressed={paused}
          >
            {paused ? "Go on" : "Hold the list"}
          </Button>
          <a
            href={exportCsvUrl(filtered)}
            download={`iogrid-audit-${new Date().toISOString().slice(0, 10)}.csv`}
            className="rounded-md border border-border-strong px-3 py-1.5 text-sm font-medium hover:bg-muted dark:border-border-strong dark:hover:bg-muted"
          >
            Export CSV
          </a>
        </div>
      </div>

      <ul
        aria-live="polite"
        aria-label="Events"
        data-testid="audit-list"
        className="space-y-2"
      >
        {filtered.length === 0 ? (
          <li className="rounded-md border border-dashed border-border-strong p-6 text-center text-sm text-muted-foreground dark:border-border-strong">
            {ownership.loading || status === "connecting" ? "Loading…" : "Nothing in this time."}
          </li>
        ) : (
          filtered.map((ev, idx) => (
            <li key={ev.id?.value ?? `${ev.occurredAtMs}-${idx}`}>
              <AuditEventCard event={ev} nowMs={nowMs} />
            </li>
          ))
        )}
      </ul>
    </div>
  );
}

const withTime = (e: AuditEvent): FeedEvent => ({
  ...e,
  occurredAtMs: e.occurredAt ? Date.parse(e.occurredAt) : Date.now(),
});

function StatusPill({
  status,
}: {
  status: "connecting" | "open" | "closed" | "error" | "unavailable";
}) {
  const map: Record<string, { dot: string; label: string }> = {
    open: { dot: "bg-success", label: "Live" },
    connecting: { dot: "bg-warning animate-pulse", label: "Connecting" },
    error: { dot: "bg-destructive", label: "Disconnected" },
    closed: { dot: "bg-muted-foreground", label: "Closed" },
    unavailable: { dot: "bg-destructive", label: "Unavailable" },
  };
  const m = map[status] ?? map.closed;
  return (
    <span
      className="inline-flex items-center gap-1.5 rounded-full bg-muted px-2 py-0.5 text-xs font-medium text-foreground dark:bg-muted dark:text-muted-foreground"
      data-testid="sse-status"
      data-status={status}
    >
      <span className={cn("h-2 w-2 rounded-full", m.dot)} aria-hidden />
      {m.label}
    </span>
  );
}

function filterCutoff(filter: FilterKey, nowMs: number): number {
  switch (filter) {
    case "24h":
      return nowMs - 24 * 60 * 60 * 1000;
    case "7d":
      return nowMs - 7 * 24 * 60 * 60 * 1000;
    case "active":
      return nowMs - 30 * 60 * 1000; // last 30 minutes
    case "all":
    default:
      return 0;
  }
}

function exportCsvUrl(events: FeedEvent[]): string {
  const header = [
    "occurred_at",
    "kind",
    "category",
    "customer",
    "destination",
    "bytes",
  ];
  const body = events.map((e) =>
    [
      e.occurredAt ?? new Date(e.occurredAtMs).toISOString(),
      e.kind,
      e.category,
      e.customerDisplayName,
      e.destinationSummary,
      e.bytes,
    ]
      .map((v) => `"${String(v ?? "").replace(/"/g, '""')}"`)
      .join(","),
  );
  const csv = [header.join(","), ...body].join("\n");
  return `data:text/csv;charset=utf-8,${encodeURIComponent(csv)}`;
}
