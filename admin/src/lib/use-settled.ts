"use client";

/* A copy of web/src/lib/use-settled.ts: whoever changes one changes the other. */

import * as React from "react";

/** As long as browsers wait before a question of their own takes a press, in milliseconds. */
export const MOMENT = 1_000;

/**
 * Whether what is shown has stood there for a moment. A press that comes sooner was meant for what stood there before: the
 * second one of a double press, or one that was on its way when the page changed by itself. A last step takes no such press.
 * Undefined: nothing has stood there yet, so what comes first takes a press at once.
 */
export function useSettled(shown: unknown): boolean {
  const [now, setNow] = React.useState({ shown, settled: true });
  // In the same render, so that no press fits between the change and the wait.
  if (now.shown !== shown) setNow({ shown, settled: now.shown === undefined });
  React.useEffect(() => {
    if (now.settled) return;
    const timer = setTimeout(() => setNow({ shown: now.shown, settled: true }), MOMENT);
    return () => clearTimeout(timer);
  }, [now]);
  return now.settled && now.shown === shown;
}
