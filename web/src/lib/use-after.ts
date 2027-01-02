"use client";

import * as React from "react";

/** `after(ms, then)`: does it once, so much later. Not any more when the page that asked for it is gone, and a new one takes the place of the last. */
export function useAfter() {
  const timer = React.useRef<ReturnType<typeof setTimeout>>();
  const gone = React.useRef(false);
  React.useEffect(() => {
    gone.current = false;
    return () => {
      gone.current = true;
      clearTimeout(timer.current);
    };
  }, []);
  return React.useCallback((ms: number, then: () => void) => {
    clearTimeout(timer.current);
    if (!gone.current) timer.current = setTimeout(then, ms);
  }, []);
}
