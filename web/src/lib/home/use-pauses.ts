"use client";

import * as React from "react";

import { useSay } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import type { HomeMac } from "@/lib/home/answer";
import { count } from "@/lib/home/macs";
import { signedOut } from "@/lib/signed-out";
import type { Wallet } from "@/lib/wallet";

/** What a call on one machine has against it, in words for its owner. */
export function whyNot(e: unknown): string {
  if (e instanceof ApiError && e.status === 401) signedOut();
  if (e instanceof ApiError && e.status === 404) return "It is not in your account any more, so nothing was changed.";
  return "That did not work, and nothing was changed. Try again in a moment.";
}

const at = (id: string) => `/api/v1/provide/machines/${encodeURIComponent(id)}`;

/** One call about one machine: what its owner does with it from any device. */
export const onMachine = {
  post: (id: string, what: "build-check" | "program" | "switch-off" | "pause", body: object) => browserApi().post(`${at(id)}/${what}`, body),
  remove: (id: string) => browserApi().del(at(id)),
};

/** A Mac as it will be when the server has heard of what was pressed. */
function as(m: HomeMac, on: boolean, since: string): HomeMac {
  const there = !!m.paused?.there;
  if (on) return { ...m, state: "paused", paused: { here: true, at: since, there } };
  if (there) return { ...m, paused: { here: false, there } };
  return { ...m, state: "starts", paused: undefined, why: "In a moment it takes work again." };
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
  const [pressed, setPressed] = React.useState<Record<string, { on: boolean; at: string }>>({});
  const [busy, setBusy] = React.useState<string[]>([]);

  // The answer has it now: from then on it counts, and not what was pressed here.
  React.useEffect(() => {
    if (!macs) return;
    setPressed((was) => {
      const open = Object.entries(was).filter(([id, { on }]) => macs.some((m) => m.id === id && !!m.paused?.here !== on));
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
    const name = which.length === 1 ? which[0]!.name : `${count(which.length)} Macs`;
    const works = which.some((m) => m.now.length > 0);
    say(
      failed[0]
        ? whyNot(failed[0].reason)
        : on
          ? `${name} ${which.length === 1 ? "is" : "are"} paused.${works ? " What runs there goes to its end." : ""}`
          : `${name} ${which.length === 1 ? "goes" : "go"} on.`,
    );
    again();
  };

  return {
    macs: macs?.map((m) => (pressed[m.id] && pressed[m.id]!.on !== !!m.paused?.here ? as(m, pressed[m.id]!.on, pressed[m.id]!.at) : m)) ?? null,
    busy,
    press: (which, on) => void press(which, on),
  };
}
