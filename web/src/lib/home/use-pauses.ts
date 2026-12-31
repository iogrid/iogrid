"use client";

import * as React from "react";

import { useSay } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import type { HomeMac } from "@/lib/home/answer";
import { count, openLines } from "@/lib/home/macs";
import { GOES_ON } from "@/lib/machine";
import { signedOut } from "@/lib/signed-out";
import { NOT_A_MEMBER } from "@/lib/team";
import type { Wallet } from "@/lib/wallet";

/** What a call on one machine has against it, in words for its owner. */
export function whyNot(e: unknown): string {
  if (e instanceof ApiError && e.status === 401) signedOut();
  if (e instanceof ApiError && e.status === 404) return "It is not in your account any more, so nothing was changed.";
  if (e instanceof ApiError && e.code === "owner_or_admin_only") return NOT_A_MEMBER;
  if (e instanceof ApiError && e.code === "still_at_work") return "The old one has given a sign in the meantime, so they are two computers. Nothing was changed.";
  return "That did not work, and nothing was changed. Try again in a moment.";
}

const at = (id: string) => `/api/v1/provide/machines/${encodeURIComponent(id)}`;

/** One call about one machine: what its owner does with it from any device. */
export const onMachine = {
  post: (id: string, what: "build-check" | "program" | "switch-off" | "pause" | "other-computer", body: object) => browserApi().post(`${at(id)}/${what}`, body),
  /** `sameAs`: it is that one, set up again, which gets its name. */
  remove: (id: string, sameAs?: string) => browserApi().del(at(id) + (sameAs ? `?same_as=${encodeURIComponent(sameAs)}` : "")),
};

interface Pressed {
  on: boolean;
  at: string;
}

/**
 * The machine hears of "Go on" with a heartbeat, and the next one has its new state. So long the old state
 * may be that of the pause that has just ended.
 */
const HEARS_MS = 30_000;
/** By then it has asked for work again, and says so. */
const ASKS_MS = 8_000;

/** Whether what was pressed here still counts, and not yet the answer. */
const counts = (m: HomeMac, { on, at }: Pressed) =>
  !!m.paused?.here !== on || (!on && !!m.paused?.unnamed && Date.now() - Date.parse(at) < HEARS_MS);

/** A Mac as it will be when the server has heard of what was pressed. */
function as(m: HomeMac, { on, at: since }: Pressed): HomeMac {
  const there = !!m.paused?.there && !m.paused.unnamed;
  if (on) return { ...m, state: "paused", paused: { here: true, at: since, there } };
  if (there) return { ...m, paused: { here: false, there } };
  return { ...m, state: "starts", paused: undefined, why: GOES_ON };
}

export interface Pauses {
  /** The Macs of the answer, with what was pressed here already in them. Null: they are not known. */
  macs: HomeMac[] | null;
  /** The ids that wait for the server. */
  busy: string[];
  /** Pauses them, or takes that back. */
  press: (macs: HomeMac[], on: boolean) => void;
}

/**
 * "Pause" and "Go on" for the Macs of whoever is signed in, from any device. What is pressed shows at once,
 * and goes back when the server says no (an optimistic change with rollback).
 */
export function usePauses({ macs, again }: Pick<Wallet, "macs" | "again">): Pauses {
  const say = useSay();
  const [pressed, setPressed] = React.useState<Record<string, Pressed>>({});
  const [busy, setBusy] = React.useState<string[]>([]);

  // The answer has it now: from then on it counts, and not what was pressed here.
  React.useEffect(() => {
    if (!macs) return;
    setPressed((was) => {
      const open = Object.entries(was).filter(([id, now]) => macs.some((m) => m.id === id && counts(m, now)));
      return open.length === Object.keys(was).length ? was : Object.fromEntries(open);
    });
  }, [macs]);

  const press = async (which: HomeMac[], on: boolean) => {
    const now = { on, at: new Date().toISOString() };
    const ids = which.map((m) => m.id);
    setBusy((was) => [...was, ...ids]);
    setPressed((was) => ({ ...was, ...Object.fromEntries(ids.map((id) => [id, now])) }));
    const done = await Promise.allSettled(ids.map((id) => onMachine.post(id, "pause", { on })));
    const failed = done.flatMap((d, i) => (d.status === "rejected" ? [{ id: ids[i]!, reason: d.reason as unknown }] : []));
    if (failed.length) setPressed((was) => Object.fromEntries(Object.entries(was).filter(([id]) => !failed.some((f) => f.id === id))));
    setBusy((was) => was.filter((id) => !ids.includes(id)));
    const name = which.length === 1 ? which[0]!.name : `${count(which.length)} computers`;
    const works = which.some((m) => m.now.length > 0) ? " What runs there goes to its end." : "";
    const lines = which.map(openLines).find(Boolean) ?? "";
    say(
      failed[0]
        ? whyNot(failed[0].reason)
        : on
          ? `${name} ${which.length === 1 ? "is" : "are"} paused.${works}${lines}`
          : `${name} ${which.length === 1 ? "goes" : "go"} on.`,
    );
    again();
    if (!on && failed.length < ids.length) setTimeout(again, ASKS_MS);
  };

  return {
    macs: macs?.map((m) => (pressed[m.id] && counts(m, pressed[m.id]!) ? as(m, pressed[m.id]!) : m)) ?? null,
    busy,
    press: (which, on) => void press(which, on),
  };
}
