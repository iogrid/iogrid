"use client";

import * as React from "react";

import { isOff, isOver, listPrograms, oneProgram, readLog, why, type Program } from "@/lib/programs";

/** So often a page looks again while somebody sees it. */
const AGAIN = 4_000;

/** Calls `look` now, again and again, and when he comes back to the page. It says whether to go on. */
function useLook(look: () => Promise<boolean>, on: React.DependencyList) {
  const now = React.useRef(look);
  now.current = look;
  React.useEffect(() => {
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const go = async () => {
      clearTimeout(timer);
      const more = document.visibilityState === "hidden" || (await now.current());
      clearTimeout(timer);
      if (!gone && more) timer = setTimeout(go, AGAIN);
    };
    const back = () => void go();
    window.addEventListener("focus", back);
    void go();
    return () => {
      gone = true;
      clearTimeout(timer);
      window.removeEventListener("focus", back);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `look` is always the newest one
  }, on);
}

export interface Seen<T> {
  now?: T;
  /** Programs are not switched on. */
  off?: boolean;
  failed?: string;
}

/** The programs of a workspace, as they are now. */
export function usePrograms(workspace: string) {
  const [seen, setSeen] = React.useState<Seen<Program[]>>({});
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  useLook(async () => {
    try {
      const { programs } = await listPrograms(workspace);
      if (!Array.isArray(programs)) throw new Error("not a list");
      setSeen({ now: programs });
    } catch (e) {
      if (isOff(e)) {
        setSeen({ now: [], off: true });
        return false;
      }
      setSeen((before) => ({ ...before, failed: why(e) }));
    }
    return true;
  }, [workspace, asked]);
  return { ...seen, again };
}

/** One of them. When it is over, nobody asks any more. */
export function useProgram(workspace: string, id: string) {
  const [seen, setSeen] = React.useState<Seen<Program>>({});
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  useLook(async () => {
    try {
      const now = await oneProgram(workspace, id);
      setSeen({ now });
      return !isOver(now);
    } catch (e) {
      setSeen((before) => ({ ...before, off: isOff(e), failed: why(e) }));
      return !isOff(e);
    }
  }, [workspace, id, asked]);
  return { ...seen, again, set: (now: Program) => setSeen({ now }) };
}

/** The browser keeps so many letters of a log. */
const KEPT = 400_000;

/** What one copy writes. `over`: it is read once more, and then no longer. */
export function useLog(workspace: string, id: string, copy: number, over: boolean) {
  const [text, setText] = React.useState<string>();
  const [failed, setFailed] = React.useState(false);
  const at = React.useRef({ next: 0, run: "" });
  React.useEffect(() => {
    at.current = { next: 0, run: "" };
    setText(undefined);
  }, [workspace, id, copy]);
  useLook(async () => {
    try {
      let part = await readLog(workspace, id, copy, at.current.next);
      // Its computer went away, and it writes anew on another one.
      const anew = !!at.current.run && part.run !== at.current.run;
      if (anew && at.current.next > 0) part = await readLog(workspace, id, copy, 0);
      at.current = { next: part.next, run: part.run };
      setText((before) => ((anew ? "" : (before ?? "")) + part.text).slice(-KEPT));
      setFailed(false);
    } catch {
      setFailed(true);
      return true;
    }
    return !over;
  }, [workspace, id, copy, over]);
  return { text, failed };
}
