"use client";

import * as React from "react";
import { toast } from "sonner";

import { In } from "@/design/small";
import { Still } from "@/design/still";
import { ApiError } from "@/lib/api";
import { useSettled } from "@/lib/use-settled";

/** What did not work. That somebody else has done it already is no mistake, and is not said like one. */
export function sayProblem(e: unknown, before = "") {
  const { message } = e as Error;
  if (e instanceof ApiError && e.code === "already_handled") toast.info(`Somebody has done it already: ${message}`);
  else toast.error(before + message);
}

/** Sends one thing at a time. */
export function useSend() {
  const [busy, setBusy] = React.useState(false);
  /** Whether it worked; otherwise it says why not. */
  const send = async (call: () => Promise<unknown>, before?: string): Promise<boolean> => {
    setBusy(true);
    try {
      await call();
      return true;
    } catch (e) {
      sayProblem(e, before);
      return false;
    } finally {
      setBusy(false);
    }
  };
  return { busy, send };
}

interface Line {
  key: string;
  says: React.ReactNode;
  at: number;
}

export interface DoneList {
  lines: Line[];
  say: (key: string, says: React.ReactNode) => void;
  /** It was done here after the last look, so the list that still names it is the older one. */
  hides: (key: string) => boolean;
}

/** What somebody has done in a list. It stays as one line as long as the page is open. `at`: when the list was read. */
export function useDone(at: number | null): DoneList {
  const [lines, setLines] = React.useState<Line[]>([]);
  return {
    lines,
    say: (key, says) => setLines((all) => [...all.filter((l) => l.key !== key), { key, says, at: Date.now() }]),
    hides: (key) => lines.some((l) => l.key === key && l.at >= (at ?? 0)),
  };
}

/** What was just done, in one line. It takes the place that the keys had, when their button is gone. */
export function Done({ children }: { children: React.ReactNode }) {
  const ref = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    if (!document.activeElement || document.activeElement === document.body) ref.current?.focus({ preventScroll: true });
  }, []);
  return (
    <div ref={ref} className="key done" role="status" tabIndex={-1}>
      <In />
      <div>{children}</div>
    </div>
  );
}

/**
 * Things to decide, one card each, and above them what was decided. The list changes by itself, so for a moment after a
 * change it takes no press: that one was meant for what stood there before.
 */
export function Cases({ keys, done, children }: { keys: string[] | null; done: DoneList; children: React.ReactNode }) {
  const ready = useSettled(keys?.join(" "));
  return (
    <Still ready={ready}>
      <ul className="cases">
        {done.lines.map((line) => (
          <li key={`done ${line.key}`} className="case card">
            <Done>{line.says}</Done>
          </li>
        ))}
        {children}
      </ul>
    </Still>
  );
}
