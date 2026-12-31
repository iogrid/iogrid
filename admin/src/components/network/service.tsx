"use client";

import * as React from "react";

import { Head, Section, Trouble } from "@/design";
import { read, useLook } from "@/lib/look";

import { Answers } from "./answers";
import { type AiReport, type BuildHealth, type BuildSpan, kindName, type VpnSpan } from "./data";
import { NO } from "./network";
import { dayName, type Line, ms, Numbers, number, share, spanName, within } from "./numbers";

const EVERY = 300_000;

/** How many connections, builds and answers of the AI worked, and how long they took. Sums only: nobody can be seen here. */
export function Service() {
  const vpn = useLook(() => read<{ spans: VpnSpan[] }>("/api/v1/admin/network/health"), EVERY);
  const work = useLook(() => read<{ spans: BuildSpan[] }>("/api/v1/admin/work/health"), EVERY);
  const ai = useLook(() => read<AiReport>("/api/v1/admin/ai/health"), EVERY);
  return (
    <>
      <Head title="How the service does" lead="How many connections, builds and answers of the AI worked in the last 24 hours and the last 7 days, and how long they took." back={{ href: "/network", word: "Network" }} />
      <div className="sec end">
        <Section title="Connections of the VPN">
          {vpn.error ? <Trouble>The connections could not be loaded: {vpn.error}</Trouble> : null}
          {vpn.data ? <Vpn spans={vpn.data.spans} /> : vpn.error ? null : <Wait />}
        </Section>
        <Section title="Builds">
          {work.error ? <Trouble>The builds could not be loaded: {work.error}</Trouble> : null}
          {work.data ? <Builds spans={work.data.spans} /> : work.error ? null : <Wait />}
        </Section>
        <Section title="Answers of the AI">
          {ai.error ? <Trouble>The answers of the AI could not be loaded: {ai.error}</Trouble> : null}
          {ai.data ? <Answers report={ai.data} /> : ai.error ? null : <Wait />}
        </Section>
      </div>
    </>
  );
}

const Wait = () => <p className="soft none">It is being looked at.</p>;

function Vpn({ spans }: { spans: VpnSpan[] }) {
  const began = (s: VpnSpan) => s.connected + s.failed + s.unknown;
  const reasons = [...new Set([...Object.keys(NO), ...spans.flatMap((s) => Object.keys(s.turned_away))])];
  const days = [...new Set(spans.map((s) => s.turned_since))];
  const lines: Line[] = [
    ["Phones that got a computer", spans.map((s) => number(began(s)))],
    ["Connected", spans.map((s) => share(s.connected, began(s)))],
    ["Did not connect", spans.map((s) => share(s.failed, began(s)))],
    ["The computer said nothing about it", spans.map((s) => share(s.unknown, began(s)))],
    ["Half were connected within", spans.map((s) => within(ms(s.half_ms)))],
    ["Nine of ten were connected within", spans.map((s) => within(ms(s.nine_ms)))],
    ["Connections whose time is known", spans.map((s) => number(s.timed))],
    ...reasons.map((why): Line => [`Turned away: ${NO[why] ?? why.replace(/_/g, " ")}`, spans.map((s) => number(s.turned_away[why] ?? 0))]),
  ];
  return (
    <>
      <Numbers about="VPN" columns={spans.map((s) => spanName(s.hours))} lines={lines} />
      <p className="soft" style={{ marginTop: 16, maxWidth: 760 }}>
        Connected means that the phone and the computer agreed on their keys. The last two minutes are left out: a computer reports once a minute. A time is right to about a second. Phones that were turned away are counted by whole days,
        {" "}from the begin of {days.map(dayName).join(" and of ")} on (UTC).
      </p>
    </>
  );
}


const NONE: Omit<BuildHealth, "kind"> = { ordered: 0, succeeded: 0, failed_theirs: 0, failed_ours: 0, failed_unknown: 0, cancelled: 0, open: 0 };

function Builds({ spans }: { spans: BuildSpan[] }) {
  const kinds = [...new Set(spans.flatMap((s) => s.kinds.map((k) => k.kind)))];
  if (!kinds.length) return <p className="soft none">Nobody ordered a build in this time.</p>;
  return (
    <>
      {kinds.map((kind) => {
        const all = spans.map((s) => ({ ...NONE, ...s.kinds.find((k) => k.kind === kind) }));
        const lines: Line[] = [
          ["Ordered", all.map((b) => number(b.ordered))],
          ["Went well", all.map((b) => share(b.succeeded, b.ordered))],
          ["Failed at the customer's own command, source or time limit", all.map((b) => share(b.failed_theirs, b.ordered))],
          ["Failed at a computer or at ioGrid", all.map((b) => share(b.failed_ours, b.ordered))],
          ["Failed, and nobody said why", all.map((b) => share(b.failed_unknown, b.ordered))],
          ["Cancelled", all.map((b) => share(b.cancelled, b.ordered))],
          ["Waits or runs now", all.map((b) => number(b.open))],
          ["Half waited for a computer no longer than", all.map((b) => within(b.wait_half_s))],
          ["Nine of ten waited no longer than", all.map((b) => within(b.wait_nine_s))],
          ["Half of those that went well ran no longer than", all.map((b) => within(b.run_half_s))],
          ["Nine of ten of them ran no longer than", all.map((b) => within(b.run_nine_s))],
        ];
        return (
          <div key={kind} style={{ marginBottom: 32 }}>
            <Numbers about={`${kindName(kind)}s`} columns={spans.map((s) => spanName(s.hours))} lines={lines} />
          </div>
        );
      })}
      <p className="soft" style={{ maxWidth: 760 }}>A build counts by the time when it was ordered. Phones in the browser are not counted here.</p>
    </>
  );
}
