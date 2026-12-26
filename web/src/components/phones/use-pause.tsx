"use client";

import * as React from "react";

import { useSay } from "@/design";
import { FOR_GOOD, pausePhone, pausesHere, why, type Phone } from "@/lib/phones";

import { Question } from "./question";

/** Pauses a phone from outside of it. Only with one that was made for one time that is the end of it, so only there it asks. */
export function usePause(workspace: string, onChanged: () => void, onGone: (name: string) => void) {
  const say = useSay();
  const [busy, setBusy] = React.useState<string>();
  const [asks, setAsks] = React.useState<Phone>();
  const now = async ({ id, name, stays }: Phone) => {
    setBusy(id);
    pausesHere(id);
    try {
      await pausePhone(workspace, id);
      if (stays) say(`${name} is paused.`); // what became of the things on it nobody knows yet
      else onGone(name);
    } catch (e) {
      say(`${name} is not paused. ${why(e)}`);
    }
    setBusy(undefined);
    onChanged();
  };
  const last = React.useRef<Phone>();
  if (asks) last.current = asks;
  const name = last.current?.name;
  return {
    busy,
    /** The question is open. */
    asks: !!asks,
    ask: (phone: Phone) => (phone.stays ? void now(phone) : setAsks(phone)),
    question: (
      <Question open={!!asks} title={`Pause ${name}?`} yes="Pause it" no="Keep it open" onClose={() => setAsks(undefined)} onYes={() => void now(last.current!)}>
        {FOR_GOOD}
      </Question>
    ),
  };
}
