"use client";

import * as React from "react";

/** How much room the two sides of Home take. Nothing in it says what is on them. */
export interface Shape {
  /** The side that is one line and no box. */
  folded: "in" | "out" | null;
  /** Of what comes in and what goes out, in pixels. */
  heights: [number, number];
}

const KEY = "iogrid-home-shape";

/**
 * The answer takes two or three seconds, and by then somebody is about to press. Until it is there the sides take the
 * room that they had the last time, so the balance between them stays where it is. Only this browser remembers it, for
 * one width of the window. Whoever comes for the first time sees both sides alike.
 *
 * @param folded undefined while it is not known what is on the sides
 */
export function useShape(folded: Shape["folded"] | undefined) {
  const stage = React.useRef<HTMLDivElement>(null);
  const [last, setLast] = React.useState<Shape | null>(null);
  // Before the browser paints, or it would move after all.
  React.useLayoutEffect(() => setLast(lastTime()), []);
  React.useEffect(() => {
    const [comes, goes] = ["in", "out"].map((side) => stage.current?.querySelector(`:scope > .field.${side}`)?.getBoundingClientRect().height ?? 0);
    if (folded === undefined || !comes || !goes) return;
    try {
      window.localStorage.setItem(KEY, JSON.stringify({ width: window.innerWidth, folded, heights: [comes, goes] }));
    } catch {
      // the browser keeps nothing
    }
  });
  return { stage, last };
}

function lastTime(): Shape | null {
  try {
    const { width, folded, heights } = JSON.parse(window.localStorage.getItem(KEY) ?? "{}");
    return width === window.innerWidth && Array.isArray(heights) ? { folded, heights: [Number(heights[0]), Number(heights[1])] } : null;
  } catch {
    return null;
  }
}
