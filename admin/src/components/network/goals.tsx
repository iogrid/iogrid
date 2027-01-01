import * as React from "react";

import type { Did, Goal } from "./data";
import { type Line, ms, Numbers, number, share, spanName, within } from "./numbers";

/** Whoever went away before the end is no failure of ours, and counts for no goal. */
export const stayed = (d: Did) => d.asked - d.left;

/** What misses its goal says so in words too: a colour alone is not seen by everybody. */
const Held = ({ missed, says = "too slow", children }: { missed: boolean; says?: string; children: React.ReactNode }) =>
  missed ? (
    <b style={{ color: "var(--bad)" }}>
      {children} <span style={{ display: "block" }}>{says}</span>
    </b>
  ) : (
    children
  );

/** What the lines are called. One that has no name is not there. */
export type Words = {
  about: string;
  asked: string;
  answered: string;
  none?: string;
  busy?: string;
  broken: string;
  late: string;
  left: string;
  first?: [half: string, nine: string];
  whole?: [half: string, nine: string];
};

/** How those of one kind ended, against their goal. */
export function Against({ goal, spans, words }: { goal: Goal; spans: { hours: number; kinds: Did[] }[]; words: Words }) {
  const all = spans.map((s) => s.kinds.find((k) => k.kind === goal.kind) ?? NOTHING);
  const line = (name: string | undefined, of: (d: Did) => React.ReactNode, to: React.ReactNode = ""): Line[] => (name ? [[name, [...all.map(of), to]]] : []);
  const time = (part: "first" | "whole", names?: [string, string]) => [
    ...line(names?.[0], (d) => within(ms(d[`${part}_half_ms`]))),
    ...line(names?.[1], (d) => <Held missed={d.misses.includes(part)}>{within(ms(d[`${part}_nine_ms`]))}</Held>, within(ms(goal[`${part}_ms`]))),
  ];
  return (
    <Numbers
      about={words.about}
      columns={[...spans.map((s) => spanName(s.hours)), "Goal"]}
      lines={[
        ...line(words.asked, (d) => number(d.asked)),
        ...line(words.answered, (d) => <Held missed={d.misses.includes("answered")} says="too few">{share(d.answered, stayed(d), Math.floor)}</Held>, `${goal.answered_percent} %`),
        ...line(words.none, (d) => share(d.none, stayed(d))),
        ...line(words.busy, (d) => share(d.busy, stayed(d))),
        ...line(words.broken, (d) => share(d.broken, stayed(d))),
        ...line(words.late, (d) => share(d.late, stayed(d))),
        ...line(words.left, (d) => number(d.left)),
        ...time("first", words.first),
        ...time("whole", words.whole),
      ]}
    />
  );
}

const NOTHING: Did = { kind: "", asked: 0, answered: 0, none: 0, busy: 0, broken: 0, late: 0, left: 0, misses: [] };
