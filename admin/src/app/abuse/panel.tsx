"use client";

import * as React from "react";
import { toast } from "sonner";
import { browserApi } from "@/lib/api";
import { formatRelativeTime } from "@/lib/format";
import type { AbuseFilterRule, ListFiltersResponse } from "@/lib/types";

/**
 * Coerce the proto-generated `last_updated_at` field into something
 * React can safely render. gateway-bff serialises responses via Go's
 * stdlib `encoding/json` rather than `protojson`, so a
 * `*timestamppb.Timestamp` lands on the wire as the struct
 * `{"seconds": N, "nanos": M}` — NOT an RFC3339 string (#304). Pass
 * that object straight into JSX and React stringifies it to the
 * notorious literal `[object Object]`.
 *
 * Accept any of:
 *   - undefined / null      → "" (collapses to em-dash downstream)
 *   - string (RFC3339)      → returned as-is (protojson future-proof)
 *   - { seconds, nanos }    → converted to RFC3339
 */
function timestampToIso(value: unknown): string {
  if (value == null) return "";
  if (typeof value === "string") return value;
  if (typeof value === "object") {
    const v = value as { seconds?: string | number; nanos?: number };
    const secs = typeof v.seconds === "string" ? Number(v.seconds) : v.seconds;
    if (typeof secs === "number" && Number.isFinite(secs)) {
      const ms = secs * 1000 + Math.floor((v.nanos ?? 0) / 1e6);
      const d = new Date(ms);
      if (!Number.isNaN(d.getTime())) return d.toISOString();
    }
  }
  return "";
}

/**
 * AbusePanel renders the antiabuse-svc filter ruleset that gateway-bff
 * exposes via GET /api/v1/admin/abuse-queue. Three render states:
 *
 *   - loading  → centred "Loading filter ruleset…" placeholder
 *   - error    → red-toned banner explaining the failure
 *   - loaded   → the live ruleset as a divided list of rule rows
 *
 * antiabuse-svc keeps no queue of flagged events, so there is none to show.
 */
export function AbusePanel() {
  const [data, setData] = React.useState<ListFiltersResponse | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState<string | null>(null);

  React.useEffect(() => {
    browserApi()
      .get<ListFiltersResponse>("/api/v1/admin/abuse-queue")
      .then((d) => setData(d ?? { rules: [] }))
      .catch((e) => {
        const msg = (e as Error).message;
        setError(msg);
        toast.error(msg);
      })
      .finally(() => setLoading(false));
  }, []);

  if (loading) {
    return (
      <div className="rounded-md border border-border p-8 text-center text-sm text-muted-foreground dark:border-foreground">
        Loading filter ruleset…
      </div>
    );
  }
  if (error || !data) {
    return (
      <div className="rounded-md border border-destructive/20 bg-destructive/10 p-4 text-sm text-destructive-foreground dark:border-destructive-foreground dark:bg-destructive/15dark:text-destructive/30">
        Couldn&apos;t load the rules: {error}
      </div>
    );
  }

  const rules = data.rules ?? [];

  if (rules.length === 0) {
    return (
      <p className="rounded-md border border-border p-6 text-sm">
        antiabuse-svc has no active rule: nothing is blocked.
      </p>
    );
  }

  return (
    <div className="space-y-4">
      {data.ruleset_hash ? (
        <p className="text-xs text-muted-foreground">
          Active ruleset hash:{" "}
          <code className="font-mono">{data.ruleset_hash}</code>
        </p>
      ) : null}
      <ul className="divide-y divide-border rounded-md border border-border dark:divide-foreground dark:border-foreground">
        {rules.map((r) => (
          <RuleRow key={r.id || r.slug} rule={r} />
        ))}
      </ul>
    </div>
  );
}

/**
 * RuleRow renders one active filter rule. Fields map 1:1 onto
 * `iogrid.antiabuse.v1.FilterRule` (snake_case JSON from
 * protoc-gen-go). Missing optional fields collapse to an em-dash; we
 * never render skeleton-shaped rows that imply data we don't have.
 */
function RuleRow({ rule }: { rule: AbuseFilterRule }) {
  const iso = timestampToIso(rule.last_updated_at);
  return (
    <li className="flex items-center justify-between p-3 text-sm">
      <div className="min-w-0 flex-1">
        <p className="font-medium text-foreground dark:text-muted">
          <code className="font-mono">{rule.slug || rule.id || "—"}</code>
        </p>
        <p className="mt-0.5 text-xs text-muted-foreground">
          {rule.description || "—"}
        </p>
      </div>
      <div className="flex shrink-0 items-center gap-3 pl-4 text-xs text-muted-foreground">
        {rule.version ? (
          <span className="rounded bg-muted px-2 py-0.5 font-mono dark:bg-foreground">
            v{rule.version}
          </span>
        ) : null}
        <span title={iso}>{formatRelativeTime(iso || undefined)}</span>
      </div>
    </li>
  );
}
