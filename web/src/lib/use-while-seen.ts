"use client";

import * as React from "react";
import { browserApi } from "@/lib/api";

const EVERY_MS = 30_000;

/**
 * Calls `ask` at once, then every half minute while the page can be seen, and when somebody
 * comes back to it. `ask` keeps its identity between renders, or it is called each time.
 */
export function useWhileSeen(ask: () => void) {
  React.useEffect(() => {
    let last = 0;
    const now = () => {
      last = Date.now();
      ask();
    };
    const again = () => {
      // Coming back to the tab and to the window of the browser are two events.
      if (!document.hidden && Date.now() - last > 1_000) now();
    };
    now();
    const timer = setInterval(again, EVERY_MS);
    document.addEventListener("visibilitychange", again);
    window.addEventListener("focus", again);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", again);
      window.removeEventListener("focus", again);
    };
  }, [ask]);
}

/**
 * What `path` answers, kept fresh. What is known stays when the server does not answer once.
 * `set` is for the answer to a change: a question that was asked before it no longer counts.
 */
export function useFresh<T>(path: string) {
  const [value, setValue] = React.useState<T | null>(null);
  const [failed, setFailed] = React.useState(false);
  const turn = React.useRef(0);

  const set = React.useCallback((next: T) => {
    turn.current++;
    setValue(next);
    setFailed(false);
  }, []);
  const ask = React.useCallback(() => {
    const mine = ++turn.current;
    browserApi()
      .get<T>(path)
      .then(
        (next) => {
          if (mine === turn.current) set(next);
        },
        () => {
          if (mine === turn.current) setFailed(true);
        },
      );
  }, [path, set]);
  useWhileSeen(ask);

  return { value, failed, set, ask };
}
