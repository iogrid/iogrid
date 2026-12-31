"use client";

import * as React from "react";

import { Details } from "@/design";
import { when } from "@/lib/words";

import type { AiAnswers, AiGoal, AiReport, AiSpan } from "./data";
import { dayName, type Line, ms, Numbers, number, share, spanName, within } from "./numbers";
import { Table } from "./table";

const KINDS: Record<string, string> = { chat: "Answers to questions", transcription: "Speech to text", speech: "Text to speech" };
const kindOf = (kind: string) => KINDS[kind] ?? kind;

/** Whoever went away before the end is no failure of ours, and counts for no goal. */
const stayed = (a: AiAnswers) => a.asked - a.left;

/** What misses its goal says so in words too: a colour alone is not seen by everybody. */
const Held = ({ missed, says = "too slow", children }: { missed: boolean; says?: string; children: React.ReactNode }) =>
  missed ? (
    <b style={{ color: "var(--bad)" }}>
      {children} <span style={{ display: "block" }}>{says}</span>
    </b>
  ) : (
    children
  );

/** How the calls for AI ended, against the goals of the service. Sums only: nobody, and no word of anybody, can be seen here. */
export function Answers({ report: { goals, spans, hours, days } }: { report: AiReport }) {
  const asked = goals.filter((g) => [...spans, ...days].some((s) => s.kinds.some((k) => k.kind === g.kind)));
  if (!asked.length) return <p className="soft none">Nobody asked the AI in the last 30 days.</p>;
  return (
    <>
      {asked.map((goal) => (
        <div key={goal.kind} style={{ marginBottom: 32 }}>
          <Kind goal={goal} spans={spans} />
        </div>
      ))}
      <Details title="The last 24 hours, by hour">
        <Times label="The answers of the AI by hour" spans={hours} name={(s) => when(s.begin)} />
      </Details>
      <Details title="The last 30 days, by day">
        <Times label="The answers of the AI by day" spans={days} name={(s) => dayName(s.begin.slice(0, 10))} />
      </Details>
      <p className="soft" style={{ marginTop: 16, maxWidth: 760 }}>
        A call that was wrong in itself, or that its customer could not pay, is not counted. A time is rounded up: 5 s means longer than 3 s and no longer than 5 s. An answer that comes in one piece has no first word of its own. Days are days of UTC.
        Of a call we count how it ended and how long it took, never who asked, nor what.
      </p>
    </>
  );
}

function Kind({ goal, spans }: { goal: AiGoal; spans: AiSpan[] }) {
  const all = spans.map((s) => s.kinds.find((k) => k.kind === goal.kind) ?? NOTHING);
  const line = (name: string, of: (a: AiAnswers) => React.ReactNode, to: React.ReactNode = ""): Line => [name, [...all.map(of), to]];
  const [begins, part] = goal.kind === "speech" ? ["began to speak", "sound"] : ["began", "word"];
  return (
    <Numbers
      about={kindOf(goal.kind)}
      columns={[...spans.map((s) => spanName(s.hours)), "Goal"]}
      lines={[
        line("Asked", (a) => number(a.asked)),
        line("Answered", (a) => <Held missed={a.misses.includes("answered")} says="too few">{share(a.answered, stayed(a), Math.floor)}</Held>, `${goal.answered_percent} %`),
        line("Refused, no computer was there", (a) => share(a.none, stayed(a))),
        line("Refused, all computers were at work", (a) => share(a.busy, stayed(a))),
        line("Broke off at a computer or at ioGrid", (a) => share(a.broken, stayed(a))),
        line("Took too long and was stopped", (a) => share(a.late, stayed(a))),
        line("The customer went away before the end", (a) => number(a.left)),
        ...(goal.first_ms
          ? [
              line(`Half ${begins} within (first ${part})`, (a) => within(ms(a.first_half_ms))),
              line(`Nine of ten ${begins} within`, (a) => <Held missed={a.misses.includes("first")}>{within(ms(a.first_nine_ms))}</Held>, within(ms(goal.first_ms))),
            ]
          : []),
        line("Half were whole within", (a) => within(ms(a.whole_half_ms))),
        line("Nine of ten were whole within", (a) => <Held missed={a.misses.includes("whole")}>{within(ms(a.whole_nine_ms))}</Held>, within(ms(goal.whole_ms))),
      ]}
    />
  );
}

const NOTHING: AiAnswers = { kind: "", asked: 0, answered: 0, none: 0, busy: 0, broken: 0, late: 0, left: 0, misses: [] };

/** One line for each hour or day and kind, the newest on top. Those without a call are not there. */
function Times({ label, spans, name }: { label: string; spans: AiSpan[]; name: (s: AiSpan) => string }) {
  if (!spans.length) return <p className="soft none">Nobody asked the AI in this time.</p>;
  return (
    <Table label={label} heads={["When", "What", "Asked", "Answered", "Nine of ten began within", "Nine of ten were whole within"]} ends={4}>
      {[...spans].reverse().flatMap((s) =>
        s.kinds.map((a) => (
          <tr key={`${s.begin} ${a.kind}`}>
            <th scope="row" className="nw" style={{ fontWeight: 400 }}>{name(s)}</th>
            <td className="nw">{kindOf(a.kind)}</td>
            <td className="n">{number(a.asked)}</td>
            <td className="n">{share(a.answered, stayed(a), Math.floor)}</td>
            <td className="n">{a.first_nine_ms ? within(ms(a.first_nine_ms)) : ""}</td>
            <td className="n">{a.whole_nine_ms ? within(ms(a.whole_nine_ms)) : ""}</td>
          </tr>
        )),
      )}
    </Table>
  );
}
