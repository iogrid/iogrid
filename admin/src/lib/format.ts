/** What the services write, in words for the page. */

import { EventKindNames, protoEnumName } from "@/lib/proto-enum";

/**
 * Format a byte count using binary units. We always show 1 decimal so
 * the value stays stable as it grows ("1.4 GB" not "1 GB"→"2 GB").
 */
export function formatBytes(input: number | string): string {
  const n = typeof input === "string" ? Number(input) : input;
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  let val = n;
  let unit = 0;
  while (val >= 1024 && unit < units.length - 1) {
    val /= 1024;
    unit += 1;
  }
  const digits = unit === 0 ? 0 : 1;
  return `${val.toFixed(digits)} ${units[unit]}`;
}

/**
 * Convert a `google.protobuf.Timestamp` as marshalled by Go's
 * `encoding/json` ({seconds, nanos}) into milliseconds since epoch.
 * Accepts an RFC3339 string fallback for when the BFF eventually
 * switches to `protojson`. Returns `null` if the value is missing or
 * represents "never observed" (seconds === 0).
 */
export function protoTimestampToMillis(
  ts:
    | { seconds?: string | number; nanos?: number }
    | string
    | null
    | undefined,
): number | null {
  if (ts == null) return null;
  if (typeof ts === "string") {
    const parsed = Date.parse(ts);
    return Number.isFinite(parsed) ? parsed : null;
  }
  const rawSeconds = ts.seconds;
  if (rawSeconds === undefined || rawSeconds === null) return null;
  const seconds =
    typeof rawSeconds === "string" ? Number(rawSeconds) : rawSeconds;
  if (!Number.isFinite(seconds) || seconds <= 0) return null;
  const nanos = Number.isFinite(ts.nanos) ? (ts.nanos as number) : 0;
  return Math.round(seconds * 1000 + nanos / 1_000_000);
}

/**
 * Format an EventKind enum value as a human-readable label.
 *
 * Accepts either the numeric proto tag (the form gateway-bff emits via
 * `encoding/json`) or the canonical SCREAMING_SNAKE_CASE name. See #314.
 */
export function eventKindLabel(kind: string | number): string {
  const name = protoEnumName(kind, EventKindNames);
  switch (name) {
    case "EVENT_KIND_WORKLOAD_DISPATCHED":
      return "Work was given to it";
    case "EVENT_KIND_WORKLOAD_COMPLETED":
      return "Work has ended";
    case "EVENT_KIND_WORKLOAD_BLOCKED":
      return "Work was blocked";
    case "EVENT_KIND_SCHEDULER_TRANSITION":
      return "Its state has changed";
    case "EVENT_KIND_ABUSE_FLAGGED":
      return "Something looks like abuse";
    case "EVENT_KIND_EARNINGS_CREDITED":
      return "Something was earned";
    default:
      return "Something happened";
  }
}

/** Slugged category label → human-readable. */
export function categoryLabel(slug: string): string {
  if (!slug) return "General";
  return slug
    .split(/[_\-]/)
    .map((s) => s.charAt(0).toUpperCase() + s.slice(1).toLowerCase())
    .join(" ");
}
