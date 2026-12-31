"use client";

import * as React from "react";
import {
  categoryLabel,
  eventKindGlyph,
  eventKindLabel,
  formatBytes,
  formatRelativeTime,
} from "@/lib/format";
import { EventKindNames, protoEnumName, schedulerStateShortName } from "@/lib/proto-enum";
import { cn } from "@/lib/utils";
import type { AuditEvent } from "@/lib/types";

/**
 * AuditEventCard — one row of the live transparency feed.
 *
 * Event-kind discrimination (issue #319): the body of the card is
 * rendered by a switch on the canonical proto kind name — not a single
 * fallback line. Customer-bearing kinds (WORKLOAD_*, ABUSE_FLAGGED,
 * EARNINGS_CREDITED) render the customer + destination + bytes block.
 * Non-customer kinds (SCHEDULER_TRANSITION, KEEPALIVE) render an
 * event-shaped row that describes what happened instead of a phantom
 * customer. The string "Customer-X" never appears in the DOM.
 */
export interface AuditEventCardProps {
  event: AuditEvent;
  /** Re-render trigger so relative timestamps tick. */
  nowMs?: number;
}

/** The set of kinds whose semantic subject is a customer workload. */
const CUSTOMER_KINDS: ReadonlySet<string> = new Set([
  "EVENT_KIND_WORKLOAD_DISPATCHED",
  "EVENT_KIND_WORKLOAD_COMPLETED",
  "EVENT_KIND_WORKLOAD_BLOCKED",
  "EVENT_KIND_ABUSE_FLAGGED",
  "EVENT_KIND_EARNINGS_CREDITED",
]);

export function AuditEventCard({ event, nowMs }: AuditEventCardProps) {
  // gateway-bff emits proto enums as numeric tags via encoding/json, so
  // normalise to the canonical SCREAMING_SNAKE_CASE name once and branch
  // on the result. See #314.
  const kindName = protoEnumName(event.kind, EventKindNames);
  const glyph = eventKindGlyph(event.kind);
  const isBlocked = kindName === "EVENT_KIND_WORKLOAD_BLOCKED";
  const isAbuse = kindName === "EVENT_KIND_ABUSE_FLAGGED";
  const isCustomerKind = kindName !== undefined && CUSTOMER_KINDS.has(kindName);
  const accent =
    isBlocked || isAbuse
      ? "border-destructive/30 bg-destructive/10 dark:border-destructive/40 dark:bg-destructive/15"
      : kindName === "EVENT_KIND_EARNINGS_CREDITED"
        ? "border-success/30 bg-success/10 dark:border-success/40 dark:bg-success/15"
        : "border-border bg-card dark:border-border";

  return (
    <article
      data-testid="audit-event-card"
      data-kind={kindName ?? event.kind}
      className={cn("flex gap-3 rounded-md border p-3 text-sm", accent)}
    >
      <div
        aria-hidden
        className="flex h-9 w-9 flex-shrink-0 items-center justify-center rounded-full bg-muted font-mono text-base dark:bg-muted"
      >
        {glyph}
      </div>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <span className="font-medium">{eventKindLabel(event.kind)}</span>
          {isCustomerKind && event.category && !/unspecified$/i.test(event.category) ? (
            <span
              className="rounded-full bg-muted px-2 py-0.5 text-[11px] font-medium text-foreground dark:bg-muted dark:text-muted-foreground"
              data-testid="audit-category"
            >
              {categoryLabel(event.category)}
            </span>
          ) : null}
          <span className="text-xs text-muted-foreground">
            {formatRelativeTime(event.occurredAt, nowMs)}
          </span>
        </div>
        <AuditEventBody event={event} kindName={kindName} />
      </div>
    </article>
  );
}

/**
 * AuditEventBody renders the per-kind body of the card. Kept separate
 * so the parent card's chrome (icon, label, timestamp pill) can stay declarative while the body branches on event kind.
 */
function AuditEventBody({
  event,
  kindName,
}: {
  event: AuditEvent;
  kindName: string | undefined;
}) {
  switch (kindName) {
    case "EVENT_KIND_WORKLOAD_DISPATCHED":
    case "EVENT_KIND_WORKLOAD_COMPLETED":
    case "EVENT_KIND_WORKLOAD_BLOCKED":
    case "EVENT_KIND_ABUSE_FLAGGED":
    case "EVENT_KIND_EARNINGS_CREDITED":
      return <CustomerEventBody event={event} />;

    case "EVENT_KIND_SCHEDULER_TRANSITION":
      return <SchedulerTransitionBody event={event} />;

    case "EVENT_KIND_KEEPALIVE":
      // KEEPALIVE events are dropped at the SSE proxy (#323) so they
      // should never reach this card in production. If a buggy
      // upstream lets one through, surface it as a debug row rather
      // than a fake customer entry — clicking it is harmless.
      return (
        <p
          className="mt-1 truncate text-xs italic text-muted-foreground"
          data-testid="audit-event-body"
        >
          stream keep-alive
        </p>
      );

    default:
      // Forward-compat: a new EventKind added to the proto but not yet
      // mapped here renders an honest "Event" label and the metadata
      // bag if present. We never invent a customer.
      return <GenericEventBody event={event} />;
  }
}

/**
 * CustomerEventBody renders the canonical customer → destination row
 * for workload + earnings + abuse events. A provider never learns who the
 * customer is, so an event without a name says "A customer".
 */
function CustomerEventBody({ event }: { event: AuditEvent }) {
  return (
    <>
      <p
        className="mt-1 break-words text-foreground dark:text-muted-foreground"
        data-testid="audit-event-body"
      >
        <span className="font-medium">{event.customerDisplayName || "A customer"}</span>
        {event.destinationSummary ? (
          <>
            <span className="mx-1.5 text-muted-foreground">→</span>
            <span className="font-mono text-xs">{event.destinationSummary}</span>
          </>
        ) : null}
      </p>
      {event.bytes && event.bytes !== "0" ? (
        <p className="mt-0.5 text-xs text-muted-foreground">
          {formatBytes(event.bytes)} transferred
        </p>
      ) : null}
    </>
  );
}

/** What the program says when a limit of its owner is reached. None of them stops a build. */
const LIMITS: Record<string, string> = {
  PAUSED_BANDWIDTH_CAP: "Its monthly limit for internet traffic is reached, or set to 0",
  PAUSED_CPU_CAP: "Its processors are busy",
  PAUSED_MEMORY_CAP: "Much of its memory is in use",
  PAUSED_OUTSIDE_CALENDAR: "It is outside the hours that are set on it",
  PAUSED_USER_ACTIVE: "Somebody uses it",
};

/** What happened to the machine, in one sentence. */
function machineSentence(md: Record<string, string>): string {
  switch (md["transition"]) {
    case "paired":
      return "It was added to your account.";
    case "set_up_again":
      return "It was set up again. What you had switched on there is asked at the computer again.";
    case "deactivated":
      return "iogrid has stopped it.";
    case "held": {
      const says = md["held"] === "true" ? "iogrid has stopped it. It gets nothing new" : "iogrid lets it work again";
      return md["reason"] ? `${says}: ${md["reason"]}` : `${says}.`;
    }
    case "build_check_asked":
      return "You asked iogrid to check it.";
    case "removed":
      return "You removed it from your account.";
    case "build_trust":
      return md["trusted"] === "true"
        ? "iogrid lets it build private apps too."
        : "iogrid does not let it build private apps any more.";
  }
  const to = schedulerStateShortName(md["to"] ?? md["to_state"]);
  if (to === undefined) return "It has reported a change.";
  if (to === "ACTIVE") return "None of its limits is reached.";
  if (to in LIMITS) return `${LIMITS[to]}. That does not hold back builds and phones.`;
  if (to === "PAUSED_OPERATIONS") return "You paused it on the website.";
  // Programs until 0.1.7 send the same for both pauses.
  return "It was paused, on the website or at the machine itself.";
}

function SchedulerTransitionBody({ event }: { event: AuditEvent }) {
  return (
    <p
      className="mt-1 break-words text-foreground dark:text-muted-foreground"
      data-testid="audit-event-body"
    >
      {machineSentence(event.metadata ?? {})}
    </p>
  );
}

/**
 * GenericEventBody renders a future / unknown event kind by surfacing
 * any free-form metadata. Never invents a customer name.
 */
function GenericEventBody({ event }: { event: AuditEvent }) {
  const md = event.metadata ?? {};
  const entries = Object.entries(md);
  if (entries.length === 0) {
    return (
      <p
        className="mt-1 truncate text-xs italic text-muted-foreground"
        data-testid="audit-event-body"
      >
        no additional detail
      </p>
    );
  }
  return (
    <p
      className="mt-1 truncate font-mono text-xs text-muted-foreground dark:text-muted-foreground"
      data-testid="audit-event-body"
    >
      {entries.map(([k, v]) => `${k}=${v}`).join(" ")}
    </p>
  );
}
