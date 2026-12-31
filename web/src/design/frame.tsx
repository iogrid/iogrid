import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { cn } from "@/lib/utils";
import { atMost, Big } from "./amount";
import { type Tone, tone } from "./field";
import { ComputersSign, PhonesSign } from "./icons";
import { Device, type Box } from "./device";
import type { Os } from "./os";
import { Logo } from "./marks";
import { PLACES } from "./places";
import { initial } from "./small";

export interface TopLineProps {
  /** Where the logo leads whoever is signed in; with his workspace in the address. */
  home?: string;
  /** Somebody is signed in: his name or address, for the initial. Without it the line is the one of the outside. */
  me?: string | null;
  /** The door: the logo alone. */
  bare?: boolean;
  /** The colour of the logo and of the right side, where the field below them is a full one. */
  left?: string;
  right?: string;
  /** This person runs ioGrid: the way to the administrator view, which is a website of its own. */
  admin?: string;
  /** In place of "Sign in", where the page knows more of who is there. */
  enter?: React.ReactNode;
}

/** The first stop on every page for whoever moves with the keys. `to`: the id of its `main`. */
export const Skip = ({ to = "page" }: { to?: string }) => (
  <a className="btn skip" href={`#${to}`}>
    Skip to the page
  </a>
);

/** Where a stranger can go from every page. On a mobile these stand at the foot. */
const OUTSIDE = [
  [PLACES.vpn, "VPN"],
  [PLACES.phone, "Phones"],
  [PLACES.share, "Share a computer"],
  [PLACES.prices, "Prices"],
] as const;

/** The line at the top of every page: the logo leads home, and at the right is help and what is mine. */
export function TopLine({ me, home = PLACES.home, bare, left, right, admin, enter }: TopLineProps) {
  const style = { ...(left && { "--tl": left }), ...(right && { "--tr": right }) } as React.CSSProperties;
  return (
    <header className="top" style={style}>
      <Link className="logo l" href={(me ? home : "/") as Route}>
        <Logo />
        <span className="vh">io Grid home</span>
      </Link>
      <div className="me">
        {bare ? null : me ? (
          <>
            {admin ? (
              <a className="t" href={admin}>
                Administration
              </a>
            ) : null}
            <Link className={admin ? "t hide-m" : "t"} href={PLACES.help as Route}>
              Help
            </Link>
            <Link className="ava" href={PLACES.you as Route} aria-label={`You, ${me}`}>
              {initial(me)}
            </Link>
          </>
        ) : (
          <>
            {OUTSIDE.map(([href, word]) => (
              <Link key={href} className="t hide-m" href={href as Route}>
                {word}
              </Link>
            ))}
            {enter ?? (
              <Link className="t" href={PLACES.signIn as Route}>
                Sign in
              </Link>
            )}
          </>
        )}
      </div>
    </header>
  );
}

/** One end of the bar: a name, what it does, and whether it runs. */
export interface Side {
  name: string;
  says: string;
  on: boolean;
  trouble?: boolean;
  /** There is only one, and this is its kind, and its box where one knows it. */
  os?: Os;
  box?: Box;
}

export interface BarProps {
  /** Which of the three this page belongs to. */
  here?: "macs" | "balance" | "phones";
  macs: Side;
  phones: Side;
  /** Null: it is not known, and then no number stands there. */
  balance: bigint | null;
  /** Below the number: "GRID", the name of a team, or since when it is known. */
  under?: string;
  /** The balance itself is in sight. */
  away?: boolean;
  links?: { macs: string; balance: string; phones: string };
}

const LINKS = { macs: PLACES.macs, balance: PLACES.balance, phones: PLACES.phones };

/** Three links that say what is so: my Macs, my balance, my phones. The same on every page. */
export function Bar({ here, macs, phones, balance, under = "GRID", away, links = LINKS }: BarProps) {
  const at = (of: BarProps["here"]) => (here === of ? ("page" as const) : undefined);
  const end = (side: Side, sign: React.ReactNode) => (
    <>
      {sign}
      <span>
        {side.name} <small>{side.says}</small>
      </span>
    </>
  );
  // It begins with what one sees, so that whoever says it aloud finds it.
  const name = balance === null ? `Balance, ${under}` : `${atMost(balance)} ${under === "GRID" ? under : `${under}, in GRID`}, see what came in and went out`;
  return (
    <nav className="bar" aria-label="Main" data-away={away || undefined}>
      <Link href={links.macs as Route} className={cn("seg s", macs.trouble ? tone("bad") : tone("sun", macs.on))} aria-current={at("macs")}>
        {end(macs, macs.os ? <Device os={macs.os} box={macs.box} /> : <ComputersSign />)}
      </Link>
      <Link
        href={links.balance as Route}
        className="seg b"
        aria-current={at("balance")}
        aria-label={name}
      >
        <span className="num" data-testid="bar-balance">
          {balance === null ? "–" : <Big nano={balance} />}
        </span>{" "}
        <small>{under}</small>
      </Link>
      <Link href={links.phones as Route} className={cn("seg n", tone("night", phones.on))} aria-current={at("phones")}>
        {end(phones, phones.os ? <Device os={phones.os} /> : <PhonesSign />)}
      </Link>
    </nav>
  );
}

/** The head of a page: its news as the `h1`, on a field or on the ground. */
export interface HeadProps {
  title: React.ReactNode;
  tone?: Tone;
  on?: boolean;
  lead?: React.ReactNode;
  /** The news changes while he reads: it is read out when it does. */
  live?: boolean;
  back?: { href: string; word: string };
  /** What it is about, drawn beside the words. On a mobile it stands above them. */
  picture?: React.ReactNode;
  children?: React.ReactNode;
}

export function Head({ title, tone: of, on, lead, live, back, picture, children }: HeadProps) {
  const news = (
    <>
      <h1 tabIndex={-1}>{title}</h1>
      {lead ? (
        <p className="lead" style={{ marginTop: 14 }}>
          {lead}
        </p>
      ) : null}
    </>
  );
  const words = (
    <>
      {back ? (
        <Link className="back" href={back.href as Route}>
          {back.word}
        </Link>
      ) : null}
      {/* Around the heading, not in it: a status inside takes the name of the heading away. */}
      {live ? <div role="status">{news}</div> : news}
      {children}
    </>
  );
  return (
    <section className={cn("head", of && tone(of, on), picture && "mhead")}>
      <div className="in1">
        {picture ? (
          <>
            <div className="mp">{picture}</div>
            <div>{words}</div>
          </>
        ) : (
          words
        )}
      </div>
    </section>
  );
}

/** A part of a page. `more`: one word at the right of its heading. */
export interface SectionProps {
  id?: string;
  title?: React.ReactNode;
  more?: React.ReactNode;
  className?: string;
  children: React.ReactNode;
}

export function Section({ id, title, more, className, children }: SectionProps) {
  const heading = title ? <h2>{title}</h2> : null;
  return (
    <section id={id} className={cn("sec", className)}>
      {more ? (
        <div className="row between">
          {heading}
          {more}
        </div>
      ) : (
        heading
      )}
      {children}
    </section>
  );
}

const FOOT: (readonly [string, string])[] = [
  ...OUTSIDE,
  [PLACES.today, "What works today"],
  [PLACES.help, "Help"],
  ["/terms", "Terms"],
  ["/privacy", "Privacy"],
];

export const Foot = () => (
  <footer className="foot">
    <div>
      {FOOT.map(([href, word]) => (
        <Link key={href} href={href as Route}>
          {word}
        </Link>
      ))}
    </div>
  </footer>
);
