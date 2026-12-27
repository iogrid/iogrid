import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { cn } from "@/lib/utils";
import { atMost, Big, short, width } from "./amount";
import { type Tone, tone } from "./field";
import { In } from "./marks";

export interface StageSide {
  tone: Tone;
  on?: boolean;
  /** One line and no box: there is nothing on this side. */
  folded?: boolean;
  /** Nothing yet, and an offer. */
  fresh?: boolean;
  children?: React.ReactNode;
}

export interface StageProps {
  in: StageSide;
  out: StageSide;
  /** The `Plate`. */
  children: React.ReactNode;
  busy?: boolean;
  /** How much room the sides had the last time (`useShape`): they take it while it is looked up what is on them. */
  last?: { folded: "in" | "out" | null; heights: [number, number] } | null;
}

/** In, balance, out: always in this order. On a computer from left to right, on a mobile from top to bottom. */
export const Stage = React.forwardRef<HTMLDivElement, StageProps>(function Stage({ in: comes, out: goes, children, busy, last }, ref) {
  const was = busy ? last : null;
  const folded = was ? was.folded : comes.folded ? "in" : goes.folded ? "out" : null;
  const seam = folded === "in" ? "30%" : folded === "out" ? "70%" : "50%";
  const side = (at: "in" | "out", { tone: of, on, fresh, children: inside }: StageSide) => (
    <section
      className={cn(tone(of, on), at, folded === at && "fold", fresh && "fresh")}
      style={was ? { minHeight: was.heights[at === "in" ? 0 : 1] } : undefined}
      aria-label={at === "in" ? "What comes in" : "What goes out"}
    >
      {inside}
    </section>
  );
  return (
    <div ref={ref} className={cn("stage home", busy && "ld")} aria-busy={busy || undefined} style={{ "--seam": seam } as React.CSSProperties}>
      {side("in", comes)}
      {children}
      {side("out", goes)}
    </div>
  );
});

/** A name in the headline of a side: on a computer it has lines of its own, two at most. */
export const Name = ({ children }: { children: React.ReactNode }) => <span className="nm">{children}</span>;

/** The headline of a side: it says what is so, and leads to what it speaks of. */
export const News = ({ href, children }: { href?: string; children: React.ReactNode }) => (
  <h2>{href ? <Link href={href as Route}>{children}</Link> : children}</h2>
);

export interface PlateProps {
  /** Null: a part of it is not known, and then no sum is shown. `state` or `parts` says why. */
  balance: bigint | null;
  /** The last one that was known, while the new one is looked up. */
  last?: bigint | null;
  loading?: boolean;
  /** "My own" or the name of a team, where there is more than one balance. */
  whose?: React.ReactNode;
  /** "14.24 dollars", where the price is known. */
  dollars?: string | null;
  testMoney?: boolean;
  bought?: bigint | null;
  /** Undefined: nothing was ever earned. */
  earned?: bigint | null;
  /** "bought or given": some of it was a present. */
  boughtWord?: string;
  /** Earned and not here yet. */
  coming?: bigint | null;
  /** Where that goes, when it is not to here: "to your wallet". */
  comingTo?: string;
  /** A payment that is on its way, or a part that does not answer. One or two lines. */
  children?: React.ReactNode;
  /** Buy, Send. */
  actions?: React.ReactNode;
  /** The last line: "Two things are on." and one word. */
  below?: React.ReactNode;
  href?: string;
}

/** The balance, large. It is one number, and it says what it is made of. */
/** What is pressed stands right below the number, which has its height from the first picture on: nothing that is answered later moves it. */
export const Plate = React.forwardRef<HTMLElement, PlateProps>(function Plate(
  { balance, last, loading, whose, dollars, testMoney, bought, earned, boughtWord = "bought", coming, comingTo, children, actions, below, href = "/balance" },
  ref,
) {
  const shown = balance ?? last ?? null;
  const size = { "--len": shown === null ? 1 : width(shown).toFixed(2) } as React.CSSProperties;
  const parts =
    loading || balance === null || !earned || earned <= 0n || bought == null ? null : bought > 0n ? (
      <p className="eq">
        <b>{atMost(bought)}</b> {boughtWord} + <b>{atMost(earned)}</b> earned
      </p>
    ) : (
      <p className="eq">All of it earned</p>
    );
  return (
    <section className="plate" aria-label="Balance" aria-busy={loading || undefined} ref={ref}>
      {whose ? <div className="whose">{whose}</div> : null}
      <div className="pl">
        <div className="sum">
          {loading ? (
            <>
              <span className="num bal" style={{ ...size, color: "var(--edge)" }} aria-hidden="true">
                {shown === null ? "–" : <Big nano={shown} />}
              </span>
              <p className="unit" role="status">
                One moment, we look it up
              </p>
            </>
          ) : balance === null ? (
            <>
              <span className="num bal" style={{ ...size, color: "var(--edge)" }} aria-hidden="true">
                –
              </span>
              <p className="unit" />
            </>
          ) : (
            <>
              <Link
                className="num bal"
                style={size}
                href={href as Route}
                aria-label={`${atMost(balance)} GRID, see what came in and went out`}
                data-testid="balance"
              >
                <Big nano={balance} />
              </Link>
              <p className="unit">
                <b>GRID</b> {dollars ? <span className="nb">{dollars}{testMoney ? "," : ""}</span> : null}{" "}
                {testMoney ? <span className="nb">test money</span> : null}
              </p>
            </>
          )}
        </div>
        {actions ? <div className="two1">{actions}</div> : null}
      </div>
      {parts}
      {children}
      {!loading && coming && coming > 0n ? (
        <p className="way">
          <In />
          <span>
            <b>+{short(coming)}</b> on its way{comingTo ? ` ${comingTo}` : ""}
          </span>
        </p>
      ) : null}
      {below ? <div className="all">{below}</div> : null}
    </section>
  );
});
