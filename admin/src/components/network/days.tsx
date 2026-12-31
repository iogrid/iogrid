"use client";

import * as React from "react";

import { Details } from "@/design";

import { Table } from "./table";

export interface DaysProps {
  /** What is counted, as the name of the picture: "VPN traffic". */
  title: string;
  /** Days that have something, in any order; `day` is the beginning of a day in UTC. */
  days: { day: string; value: number }[];
  /** The number with its unit. */
  words: (value: number) => string;
  /** The day of today, for the tests. */
  now?: number;
  /** How many days, today the last. */
  length?: number;
}

const DAY = 86_400_000;
const dayName = (at: number, year = false) =>
  new Date(at).toLocaleDateString("en-GB", { timeZone: "UTC", day: "numeric", month: "short", ...(year ? { year: "numeric" } : {}) });

/** All the days without a gap: one that nobody has an answer for had nothing. */
export function everyDay(days: DaysProps["days"], now: number, length: number) {
  const sums = new Map<number, number>();
  for (const { day, value } of days) {
    const at = Math.floor(Date.parse(day) / DAY) * DAY;
    sums.set(at, (sums.get(at) ?? 0) + value);
  }
  const today = Math.floor(now / DAY) * DAY;
  return Array.from({ length }, (_, i) => {
    const at = today - (length - 1 - i) * DAY;
    return { at, value: sums.get(at) ?? 0 };
  });
}

/** One bar for each day, in one colour. A finger, a mouse or the arrow keys say the number of a day; the table has all. */
export function Days({ title, days, words, now = Date.now(), length = 30 }: DaysProps) {
  const all = everyDay(days, now, length);
  const most = Math.max(...all.map((d) => d.value));
  const [on, setOn] = React.useState<number | null>(null);
  const shown = on === null ? null : all[on];
  const sum = all.reduce((n, d) => n + d.value, 0);
  return (
    <figure className="days">
      <figcaption>
        <b>{title}</b>
        <span aria-live="polite">{shown ? `${dayName(shown.at)}: ${words(shown.value)}` : `${words(sum)} in ${length} days`}</span>
      </figcaption>
      <div
        className="bars"
        role="img"
        tabIndex={0}
        aria-label={`${title}, one bar for each of the last ${length} days. The most on one day: ${words(most)}.`}
        onPointerLeave={() => setOn(null)}
        onBlur={() => setOn(null)}
        onKeyDown={(e) => {
          const step = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
          if (!step) return;
          e.preventDefault();
          setOn((at) => Math.min(length - 1, Math.max(0, (at ?? (step > 0 ? -1 : length)) + step)));
        }}
      >
        {all.map((d, i) => (
          <span key={d.at} className={on === i ? "on" : undefined} onPointerEnter={() => setOn(i)} onPointerDown={() => setOn(i)}>
            {/* A day that had something can be seen, also beside a very large one. */}
            <i style={{ height: d.value ? `max(3px, ${(d.value / most) * 100}%)` : 0 }} />
          </span>
        ))}
      </div>
      <div className="ends soft" aria-hidden="true">
        <span>{dayName(all[0]!.at)}</span>
        <span>Today</span>
      </div>
      <Details title="The numbers">
        <Table label={title} heads={["Day (UTC)", title]} ends={1}>
          {[...all].reverse().map((d) => (
            <tr key={d.at}>
              <td>{dayName(d.at, true)}</td>
              <td className="n">{words(d.value)}</td>
            </tr>
          ))}
        </Table>
      </Details>
    </figure>
  );
}
