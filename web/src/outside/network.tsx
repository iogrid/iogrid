import Link from "next/link";
import type { Route } from "next";
import * as React from "react";

import { howMany, MARKS, type Service, SERVICES } from "@/content/services";
import { ButtonLink, Field, MacDrawing, SERVICE_SIGNS, type MacLook } from "@/design";
import { cn } from "@/lib/utils";

/** How far a service is, as a word. The same word everywhere. */
export const MarkOf = ({ of }: { of: Service }) => <span className={cn("wd", of.mark)}>{MARKS[of.mark]}</span>;

/** The three kinds of computer, each with its name. */
export const COMPUTERS: { name: string; look: MacLook; width: number }[] = [
  { name: "Windows", look: "tower", width: 80 },
  { name: "Linux", look: "linux", width: 106 },
  { name: "Mac", look: "mini", width: 92 },
];
export const Computers = ({ lit }: { lit?: string[] }) => (
  <ul className="pcs">
    {COMPUTERS.map(({ name, look, width }) => (
      <li key={name}>
        <MacDrawing look={look} width={width} lit={!lit || lit.includes(name)} />
        <span>{name}</span>
      </li>
    ))}
  </ul>
);

/** One line for each service between a side and the card: whole where it runs, dotted where it comes. */
function Lines({ side }: { side: "l" | "r" }) {
  const wide = 64;
  const x = (v: number) => (side === "l" ? v : wide - v);
  const turn = 7;
  return (
    <svg className={cn("lines", side)} viewBox={`0 0 ${wide} 520`} width={wide} height={520} fill="none" aria-hidden="true">
      {SERVICES.map(({ key, mark }, i) => {
        const at = 122 + (i * 324) / SERVICES.length;
        const from = 452 + i * 11;
        const down = 52 - i * 10;
        return (
          <React.Fragment key={key}>
            <path
              className={mark}
              d={`M${x(-4)} ${from}H${x(down - turn)}Q${x(down)} ${from} ${x(down)} ${from - turn}V${at + turn}Q${x(down)} ${at} ${x(down + turn)} ${at}H${x(wide)}`}
            />
            {mark === "today" ? (
              side === "l" ? (
                <rect x={x(wide - 9)} y={at - 8} width="5" height="16" rx="2.5" className="in3" />
              ) : (
                <circle cx={x(wide - 9)} cy={at} r="5" className="out3" />
              )
            ) : null}
          </React.Fragment>
        );
      })}
    </svg>
  );
}

/** The card in the middle: one network, and the five lines of what it does. */
export function Network() {
  const [today, coming] = howMany();
  return (
    <section className="net" aria-label="One network">
      <Lines side="l" />
      <h2>
        One network. <small>Made of people’s own computers.</small>
      </h2>
      <ul className="five">
        {SERVICES.map((s) => {
          const Sign = SERVICE_SIGNS[s.key];
          return (
            <li key={s.key} className={s.mark}>
              <Link href={s.page as Route}>
                <Sign />
                <span className="nm">
                  <b>{s.name}</b> <small>{s.line}</small>
                </span>{" "}
                <MarkOf of={s} />
              </Link>
            </li>
          );
        })}
      </ul>
      <p className="ft">
        <b>{today}</b> {coming}
      </p>
      <Lines side="r" />
    </section>
  );
}

/** The first screen: who shares at the left, who uses at the right, the network between them. */
export const FirstScreen = ({ share, use }: { share: React.ReactNode; use: React.ReactNode }) => (
  <div className="first">
    <Field tone="sun" on aria-label="Share your computer">
      <h1>Share your computer.</h1>
      <p className="say">Windows, Linux or Mac. One switch, and ioGrid brings the work.</p>
      <div className="acts">{share}</div>
      <div className="low">
        <Computers />
      </div>
    </Field>
    <Network />
    <Field tone="night" on aria-label="Use what others share">
      <h2>Use what others share.</h2>
      <p className="say">Pay with what your computer brought in, or buy. It is one balance.</p>
      <div className="acts">{use}</div>
      <div className="low you">
        <MacDrawing look="book" width={196} />
        <p>You, on any screen</p>
      </div>
    </Field>
  </div>
);

/** The five, each with what it is for whoever uses it and whoever shares. `mine`: for somebody who is signed in. */
export const ServiceCards = ({ as: Name = "h3", mine }: { as?: "h2" | "h3"; mine?: boolean }) => (
  <ul className="cards5">
    {SERVICES.map((s) => {
      const Sign = SERVICE_SIGNS[s.key];
      const page = mine ? s.mine : s.page;
      const runs = s.mark === "today";
      return (
        <li key={s.key}>
          <div className={cn("tile field night", runs && "on")} aria-hidden="true">
            <Sign />
          </div>
          <div className="hd">
            <Name>{s.name}</Name>
            <MarkOf of={s} />
          </div>
          <p>{s.use}</p>
          <p className="shr">
            <i className="i" aria-hidden="true" /> {s.share}
          </p>
          <p className="act">
            <ButtonLink href={page} look="line" small about={s.name}>
              {runs ? "See more" : "What it will be"}
            </ButtonLink>
          </p>
        </li>
      );
    })}
  </ul>
);
