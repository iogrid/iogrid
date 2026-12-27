"use client";

import * as React from "react";

const KEY = "iogrid-home-room";

/**
 * On a phone the balance and its two buttons stand below what comes in. That has its room before the answer is there
 * (five.css), but a Mac in trouble needs more words than fit. So it takes the room that it had the last time, and
 * the answer moves nothing. Only this browser remembers it, for one width of the window.
 *
 * @param known the answer is there
 */
export function useRoom(known: boolean) {
  const side = React.useRef<HTMLElement>(null);
  const [last, setLast] = React.useState<number>();
  // Before the browser paints, or it would move after all.
  React.useLayoutEffect(() => setLast(lastTime()), []);
  React.useEffect(() => {
    const height = side.current?.getBoundingClientRect().height;
    if (!known || !height) return;
    try {
      window.localStorage.setItem(KEY, JSON.stringify({ width: window.innerWidth, height }));
    } catch {
      // the browser keeps nothing
    }
  });
  return { side, room: known ? undefined : last };
}

function lastTime(): number | undefined {
  try {
    const { width, height } = JSON.parse(window.localStorage.getItem(KEY) ?? "{}");
    return width === window.innerWidth && typeof height === "number" ? height : undefined;
  } catch {
    return undefined;
  }
}
