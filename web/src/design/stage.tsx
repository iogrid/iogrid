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
  ref?: React.Ref<HTMLElement>;
  /** So high it is at least, in pixels, before its answer is there. */
  room?: number;
}

export interface StageProps {
  in: StageSide;
  out: StageSide;
  /** The `Plate`. */
  children: React.ReactNode;
  busy?: boolean;
  /** The lines of the services: from the left half through the plate to the right one. */
  lines?: React.ReactNode;
}

/** In, balance, out: always in this order. On a computer from left to right, on a mobile from top to bottom. */
export function Stage({ in: comes, out: goes, children, busy, lines }: StageProps) {
  const seam = comes.folded ? "30%" : goes.folded ? "70%" : "50%";
  const side = (at: "in" | "out", { tone: of, on, folded, fresh, children: inside, ref, room }: StageSide) => (
    <section
      ref={ref}
      style={room ? { minHeight: room } : undefined}
      className={cn(tone(of, on), at, folded && "fold", fresh && "fresh")}
      aria-label={at === "in" ? "What comes in" : "What goes out"}
    >
      {inside}
    </section>
  );
  return (
    <div className={cn("stage home", busy && "ld", lines && "five")} aria-busy={busy || undefined} style={{ "--seam": seam } as React.CSSProperties}>
      {lines ? (
        <>
          <div className={cn(tone(comes.tone, comes.on), "half")} />
          <div className={cn(tone(goes.tone, goes.on), "half r")} />
          <div className="plate plbg" />
        </>
      ) : null}
      {side("in", comes)}
      {children}
      {side("out", goes)}
      {lines}
    </div>
  );
}

/** A name in the headline of a side: on a computer it has lines of its own, two at most. */
export const Name = ({ children }: { children: React.ReactNode }) => <span className="nm">{children}</span>;

/** The headline of a side: it says what is so, and leads to what it speaks of. */
export const News = ({ href, long, children }: { href?: string; /** So many words that they are set smaller. */ long?: boolean; children: React.ReactNode }) => (
  <h2 className={long ? "long" : undefined}>{href ? <Link href={href as Route}>{children}</Link> : children}</h2>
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
    loading || balance === null || bought == null || balance === 0n ? null : !earned || earned <= 0n ? (
      <p className="eq">All of it {boughtWord}</p>
    ) : bought > 0n ? (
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
