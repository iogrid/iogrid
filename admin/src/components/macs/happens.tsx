"use client";

import * as React from "react";

import { Section, Trouble } from "@/design";
import { browserApi } from "@/lib/api";
import { categoryLabel, eventKindLabel, formatBytes } from "@/lib/format";
import { EventKindNames, protoEnumName } from "@/lib/proto-enum";
import { useSSE } from "@/lib/sse";
import type { AuditEvent } from "@/lib/types";
import { ago } from "@/lib/words";

/** So many of the newest stand on the page. */
const SHOWN = 50;

function parse(raw: string): AuditEvent | null {
  try {
    return JSON.parse(raw) as AuditEvent;
  } catch {
    return null;
  }
}

/** What a machine is given to do, live. The stream names its owner's customers, so it is only for us and for that owner. */
export function Happens({ id }: { id: string }) {
  const url = `${browserApi().baseUrl}/api/v1/admin/providers/${encodeURIComponent(id)}/audit/stream`;
  const { events, status } = useSSE<AuditEvent>({ url, parse });
  // A gateway in between may hold the first words back. After a while that is said.
  const [slow, setSlow] = React.useState(false);
  React.useEffect(() => {
    setSlow(false);
    if (status !== "connecting") return;
    const timer = setTimeout(() => setSlow(true), 5_000);
    return () => clearTimeout(timer);
  }, [status]);

  const says = {
    connecting: slow ? "It takes long to connect. It is still being tried." : "It is being connected.",
    open: events.length ? "Live." : "Live. Nothing has happened yet: what the Mac is given to do will stand here at once.",
    closed: "Not connected.",
    error: "The connection was lost. It is tried again by itself.",
    unavailable: "",
  }[status];

  return (
    <Section title="What it does">
      {status === "unavailable" ? (
        <Trouble>The stream has closed three times at once, so it is not tried any more. The Mac may be off, or a service of ours is being changed. Load the page again to try once more.</Trouble>
      ) : (
        <p className="soft none" role="status" data-status={status}>
          {says}
        </p>
      )}
      {events.length ? (
        <ul className="list" data-testid="events">
          {events
            .slice(-SHOWN)
            .reverse()
            .map((event, i) => (
              <Event key={event.id?.value ?? i} event={event} />
            ))}
        </ul>
      ) : null}
    </Section>
  );
}

const TROUBLE = new Set(["EVENT_KIND_WORKLOAD_BLOCKED", "EVENT_KIND_ABUSE_FLAGGED"]);

function Event({ event }: { event: AuditEvent }) {
  const kind = protoEnumName(event.kind, EventKindNames) ?? "";
  return (
    <li className="stk1" data-testid="event">
      <div className="w">
        <b style={TROUBLE.has(kind) ? { color: "var(--bad)" } : undefined}>{eventKindLabel(event.kind)}</b>
        <span>
          {whatOf(kind, event)}. {ago(event.occurredAt)}.
        </span>
      </div>
    </li>
  );
}

/** What it was about, in the words of the event itself: nothing is made up for what it does not name. */
function whatOf(kind: string, event: AuditEvent): string {
  const more = event.metadata ?? {};
  if (kind === "EVENT_KIND_SCHEDULER_TRANSITION") {
    const [from, to] = [more.from ?? more.from_state, more.to ?? more.to_state];
    return [from && to ? `From ${from} to ${to}` : "It does not say from what to what", more.reason].filter(Boolean).join(": ");
  }
  if (/WORKLOAD|ABUSE|EARNINGS/.test(kind)) {
    const bytes = event.bytes && event.bytes !== "0" ? formatBytes(event.bytes) : "";
    return [event.customerDisplayName || "For somebody whose name is missing", event.destinationSummary && `to ${event.destinationSummary}`, categoryLabel(event.category), bytes].filter(Boolean).join(", ");
  }
  return Object.entries(more).map(([name, value]) => `${name} ${value}`).join(", ") || "It says no more";
}
