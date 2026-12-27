"use client";

import * as React from "react";

import { earnedSince, loadBuilds } from "@/lib/earnings";
import type { HomeMac } from "@/lib/home/answer";
import { day, onItsWay, shareOf, today } from "@/lib/home/macs";
import { clock, inMinutes } from "@/lib/phones";
import type { EarningBuild } from "@/lib/types";
import { useWhileSeen } from "@/lib/use-while-seen";

/** What the ledger has for whoever is signed in, back to the first day of this month. */
export interface Ran {
  builds: EarningBuild[];
  /** From then on every one is there. */
  since: number;
  /** "in December", or "since 14 December" when there are too many for one page. */
  span: string;
}

/** So many at most: a page that asks longer than that shows nothing for too long. */
const MOST = 300;

async function load(): Promise<Ran> {
  const now = new Date();
  const first = new Date(now.getFullYear(), now.getMonth(), 1).getTime();
  const { builds, more } = await loadBuilds({}, (found, oldest) => found >= MOST || Date.parse(oldest.closed_at) < first);
  const oldest = builds.at(-1);
  const cut = more && oldest ? Date.parse(oldest.closed_at) : 0;
  return cut > first
    ? { builds, since: cut, span: `since ${day(cut)}` }
    : { builds: builds.filter((b) => Date.parse(b.closed_at) >= first), since: first, span: `in ${now.toLocaleDateString("en-GB", { month: "long" })}` };
}

/** Null: it is not known yet, or does not answer. What was known stays. */
export function useRan(): Ran | null {
  const [ran, setRan] = React.useState<Ran | null>(null);
  const turn = React.useRef(0);
  useWhileSeen(
    React.useCallback(() => {
      const mine = ++turn.current;
      load().then(
        (now) => mine === turn.current && setRan(now),
        () => {}, // it is asked again by itself
      );
    }, []),
  );
  return ran;
}

export interface Work {
  id: string;
  what: string;
  /** When, and for how long. */
  when: string;
  /** Null: it brings nothing, and `note` says why. */
  amount: bigint | null;
  note?: string;
}

export interface OfMac {
  /** Earned in that time, also what has not arrived yet and what runs now. */
  sum: bigint;
  /** So much of it is on its way. */
  coming: bigint;
  list: Work[];
}

const at = (iso: string) => `${today(iso) ? "Today" : day(Date.parse(iso))}, ${clock(iso)}`;

const named = ({ phone, program, ai }: { phone?: boolean; program?: boolean; ai?: boolean }, own: boolean) => {
  if (ai) return "Answers of an AI model";
  if (program) return own ? "Your program" : "Somebody’s program";
  if (phone === undefined) return own ? "A phone or an app of yours" : "A phone or an app";
  if (phone) return own ? "Your phone" : "Somebody’s phone";
  return own ? "Your app was built" : "An app was built";
};

/** What ran on one Mac, newest first: what runs now stands on top, and is in the sum once. */
export function ofMac(m: HomeMac, { builds, since }: Ran, share: number | undefined): OfMac {
  const mine = builds.filter((b) => b.provider_id === m.id);
  const running = new Map(m.now.map((r) => [r.build_id, r]));
  const now = m.now.map((r) => {
    const booked = BigInt(mine.find((b) => b.build_id === r.build_id)?.amount ?? "0");
    const so = shareOf([r], share);
    return { r, booked, amount: so > booked ? so : booked };
  });
  const list = [
    ...now.map(({ r, amount }): Work => ({
      id: r.build_id,
      what: r.phone || r.program || r.own ? named(r, r.own) : "An app is being built",
      when: r.minutes > 0 ? `Now, ${inMinutes(r.minutes)} so far` : "Now, it is just starting",
      amount: r.own ? null : amount,
      note: r.own ? "Yours: it brings nothing" : "on its way",
    })),
    ...mine
      .filter((b) => !running.has(b.build_id))
      .map((b): Work => {
        const when = b.ai ? at(b.closed_at) : `${at(b.closed_at)}, ${inMinutes(b.minutes)}`;
        const what = named({ ...b, phone: b.phone ?? (b.running || undefined) }, b.state === "own");
        if (b.state === "own") return { id: b.build_id, what, when, amount: null, note: "Yours: it brings nothing" };
        if (b.state === "refunded") return { id: b.build_id, what, when, amount: null, note: "Given back to who paid" };
        const note = b.state === "held" ? "held back" : b.state === "unknown" ? "being looked at" : onItsWay(b) > 0n ? "on its way" : undefined;
        return { id: b.build_id, what, when, amount: BigInt(b.amount), note };
      }),
  ];
  // What runs now and is not in the books yet comes on top of them.
  const rest = now.reduce((sum, { r, booked, amount }) => (r.own ? sum : sum + amount - booked), 0n);
  const sum = BigInt(earnedSince(mine, since)) + rest;
  const coming = mine.reduce((all, b) => all + onItsWay(b), 0n) + rest;
  return { sum, coming: coming < sum ? coming : sum, list };
}
