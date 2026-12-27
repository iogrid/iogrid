"use client";

import * as React from "react";

import { browserApi } from "@/lib/api";

/** How often a page looks again by itself, in milliseconds. */
export const AGAIN = 30_000;

/** What a page has seen when it looked last. */
export interface Look<T> {
  /** Null until the first look has worked. It stays when a later one does not. */
  data: T | null;
  /** Why the last look did not work. */
  error: string | null;
  /** When the look began that gave the data. */
  at: number | null;
  /** Looks again now, and ends when it has. */
  again: () => Promise<void>;
}

/**
 * Looks at once, and again after a while as long as somebody sees the page: a phone that was in a pocket looks when it is
 * taken out. An answer that comes after a newer one is thrown away.
 */
export function useLook<T>(ask: () => Promise<T>, every = AGAIN): Look<T> {
  const [seen, setSeen] = React.useState<Omit<Look<T>, "again">>({ data: null, error: null, at: null });
  const question = React.useRef(ask);
  question.current = ask;
  const turn = React.useRef(0);
  const last = React.useRef(0);

  const again = React.useCallback(async () => {
    const mine = ++turn.current;
    const at = (last.current = Date.now());
    try {
      const data = await question.current();
      if (mine === turn.current) setSeen({ data, error: null, at });
    } catch (e) {
      if (mine === turn.current) setSeen((before) => ({ ...before, error: (e as Error).message }));
    }
  }, []);

  React.useEffect(() => {
    void again();
    const look = () => {
      if (!document.hidden && Date.now() - last.current >= every - 1_000) void again();
    };
    const timer = setInterval(look, every);
    document.addEventListener("visibilitychange", look);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", look);
    };
  }, [again, every]);

  return { ...seen, again };
}

/** Reads one answer of ours. Whoever is signed out gets the sign-in page instead, which is no answer. */
export async function read<T extends object>(path: string): Promise<T> {
  return answer(await browserApi().get<T>(path));
}

export function answer<T extends object>(got: T): T {
  if (typeof got !== "object" || got === null) throw new Error("you are not signed in any more. Load the page again");
  return got;
}

/** The time now, anew every ten seconds, for "20 seconds ago". */
export function useNow(every = 10_000): number {
  const [now, setNow] = React.useState(() => Date.now());
  React.useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), every);
    return () => clearInterval(timer);
  }, [every]);
  return now;
}
