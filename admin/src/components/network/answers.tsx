"use client";

import * as React from "react";

import { Details } from "@/design";
import { when } from "@/lib/words";

import type { AiReport, AiSpan } from "./data";
import { Against, stayed, type Words } from "./goals";
import { dayName, ms, number, share, within } from "./numbers";
import { Table } from "./table";

const KINDS: Record<string, string> = { chat: "Answers to questions", transcription: "Speech to text", speech: "Text to speech" };
const kindOf = (kind: string) => KINDS[kind] ?? kind;

/** How the calls for AI ended, against the goals of the service. Sums only: nobody, and no word of anybody, can be seen here. */
export function Answers({ report: { goals, spans, hours, days } }: { report: AiReport }) {
  const asked = goals.filter((g) => [...spans, ...days].some((s) => s.kinds.some((k) => k.kind === g.kind)));
  if (!asked.length) return <p className="soft none">Nobody asked the AI in the last 30 days.</p>;
  return (
    <>
      {asked.map((goal) => (
        <div key={goal.kind} style={{ marginBottom: 32 }}>
          <Against goal={goal} spans={spans} words={words(goal.kind)} />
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

const words = (kind: string): Words => {
  const [begins, part] = kind === "speech" ? ["began to speak", "sound"] : ["began", "word"];
  return {
    about: kindOf(kind),
    asked: "Asked",
    answered: "Answered",
    none: "Refused, no computer was there",
    busy: "Refused, all computers were at work",
    broken: "Broke off at a computer or at ioGrid",
    late: "Took too long and was stopped",
    left: "The customer went away before the end",
    first: kind === "transcription" ? undefined : [`Half ${begins} within (first ${part})`, `Nine of ten ${begins} within`],
    whole: ["Half were whole within", "Nine of ten were whole within"],
  };
};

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
