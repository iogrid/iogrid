import * as React from "react";

import { isPhone } from "@/lib/demo/calls";
import { isOwnWindow } from "@/lib/demo/own-window";

/**
 * What stands around the picture of an open phone. The picture comes first: it is as large as the page lets it be, and
 * only what is left beside or below it holds anything of ours.
 * `only`: nothing, but the small round button. `under`, `beside`: one line. `cols`: what it costs at the left, what one
 * can do at the right.
 */
export type Layout = "only" | "under" | "beside" | "cols";

interface Room {
  width: number;
  height: number;
}

/** So wide and so high is a page that has room for three columns. */
const WIDE = 960;
const HIGH = 480;
/** What a line needs below the picture, and what it needs beside it. */
const LINE = 96;
const EDGE = 104;
/** On a touch screen the picture keeps its full height, so both columns have to fit into what it leaves. */
const COLUMNS = 520;
/** A window of its own is as wide as its phone, or nearly: some systems give it a little more. */
const NEARLY = 0.15;

export function layoutOf({ width, height }: Room, shape: number, { touch, own }: { touch: boolean; own: boolean }): Layout {
  const beside = width - Math.min(width, height * shape);
  const below = height - Math.min(height, width / shape);
  const itsShape = own && Math.abs(width / height / shape - 1) < NEARLY;
  if (width >= WIDE && height >= HIGH && !itsShape && (!touch || beside >= COLUMNS)) return "cols";
  if (itsShape) return "only";
  if (below >= LINE) return "under";
  return beside >= EDGE ? "beside" : "only";
}

/** For the window as it is, and again when it changes. */
export function useLayout(shape: number): Layout {
  const look = () => layoutOf({ width: window.innerWidth, height: window.innerHeight }, shape, { touch: isPhone(), own: isOwnWindow() });
  const [layout, setLayout] = React.useState(look);
  const now = React.useRef(look);
  now.current = look;
  React.useLayoutEffect(() => {
    const changed = () => setLayout(now.current());
    changed();
    window.addEventListener("resize", changed);
    return () => window.removeEventListener("resize", changed);
  }, [shape]);
  return layout;
}
