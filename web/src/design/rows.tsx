import * as React from "react";

import { cn } from "@/lib/utils";
import { short, signed } from "./amount";
import { In, Out } from "./marks";

/** A list: a mark or a picture, two lines, one thing at the right. */
export const Rows = ({ label, className, children }: { label?: string; className?: string; children: React.ReactNode }) => (
  <ul className={cn("list", className)} aria-label={label}>
    {children}
  </ul>
);

export interface RowProps {
  title: React.ReactNode;
  more?: React.ReactNode;
  /** A small picture or a sign. `mark`: one of the two marks, which stand in the middle of their place. */
  picture?: React.ReactNode;
  mark?: "in" | "out";
  /** At the right: a button, an amount, a switch. On a mobile below the words. */
  children?: React.ReactNode;
}

export const Row = ({ title, more, picture, mark, children }: RowProps) => (
  <li className={mark ? "stk mk" : picture ? "stk" : "stk1"}>
    {mark === "in" ? <In /> : mark === "out" ? <Out /> : picture}
    <div className="w">
      <b>{title}</b>
      {more ? <span>{more}</span> : null}
    </div>
    {children}
  </li>
);

/** "+0.43 a minute", and what stands behind it. */
export const Rate = ({ nano, per = "a minute", children }: { nano: bigint; per?: string; children?: React.ReactNode }) => (
  <>
    <p className="rate">
      {signed(nano)} <small>{per}</small>
    </p>
    {children ? <p className="what">{children}</p> : null}
  </>
);

export interface LedgerLine {
  id: string;
  /** More than nothing came in, less went out. */
  amount: bigint;
  /** What he had after it. Null: that is not known. */
  then: bigint | null;
  title: string;
  /** What happened, "Open for 40 minutes". */
  more?: string;
  when: string;
  link?: { href: string; word: string };
}

export interface LedgerProps {
  lines: LedgerLine[];
  /** All that came in and went out, for a history that is complete. */
  sums?: { came: bigint; went: bigint };
}

/** What came in at the left, what went out at the right, and in between what one had then. */
export function Ledger({ lines, sums }: LedgerProps) {
  return (
    <ul className="ledger" style={{ marginTop: 14 }}>
      <li className="led hd" aria-hidden="true">
        <div className="a">
          <In /> {sums ? `${short(sums.came)} came in` : "Came in"}
        </div>
        <div className="mid">{lines.some((l) => l.then !== null) ? "Then you had" : null}</div>
        <div className="z">
          <Out /> {sums ? `${short(sums.went)} went out` : "Went out"}
        </div>
      </li>
      {lines.map((line) => {
        const came = line.amount > 0n;
        const cell = (
          <>
            <div className="w">
              <b>{line.title}</b>
              <span>
                {line.more ? `${line.more} ` : ""}
                <span className={line.more ? "dt" : undefined}>
                  {line.when}
                  {line.link ? (
                    <>
                      , <a href={line.link.href}>{line.link.word}</a>
                    </>
                  ) : null}
                </span>
              </span>
            </div>
            <span className={cn("amt", came ? "in2" : "out2")}>
              <span className="vh">{came ? "Came in: " : "Went out: "}</span>
              {signed(line.amount)}
            </span>
          </>
        );
        return (
          <li className="led" key={line.id}>
            <div className="a">{came ? cell : null}</div>
            <div className="mid">
              {line.then === null ? null : (
                <>
                  <span className="vh">Then you had </span>
                  {short(line.then)}
                </>
              )}
            </div>
            <div className="z">{came ? null : cell}</div>
          </li>
        );
      })}
    </ul>
  );
}
