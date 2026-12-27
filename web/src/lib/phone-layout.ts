import * as React from "react";

import { bodyOf, shortSide, type Size } from "@/lib/demo/body";
import { isPhone } from "@/lib/demo/calls";
import { isOwnWindow } from "@/lib/demo/own-window";
import type { Platform } from "@/lib/platform";

/**
 * What stands around the picture of an open phone.
 *
 * On a mobile the picture comes first: it is as large as the page lets it be, and only what is left beside or below it
 * holds anything of ours. `only`: nothing, but the small round button. `under`, `beside`: one line.
 *
 * On a computer, and on a tablet, the picture lies in the body of a phone. `bar`: what one can do stands above it.
 * `cols`: what it costs stands at the left, and what one can do at the right.
 */
export type Layout = "only" | "under" | "beside" | "cols" | "bar";

/** A window of its own is the phone and its bar, however large somebody makes it. `touch`: a finger is what it is used with. */
interface Where {
  own: boolean;
  touch: boolean;
}

/** The shorter side of the smallest tablet. */
const TABLET = 600;
/** So wide and so high is a page that has room for three columns. */
const WIDE = 960;
const HIGH = 480;
/** What a line needs below the picture, and what it needs beside it. */
const LINE = 96;
const EDGE = 104;
/** The phone has the whole height of the page, so both columns have to fit into what it leaves. */
const COLUMNS = 560;

/** Whether the picture lies in the body of a phone. */
export const inBody = ({ width, height }: Size, touch: boolean): boolean => !touch || Math.min(width, height) >= TABLET;

export function layoutOf(room: Size, shape: number, kind: Platform, { own, touch }: Where): Layout {
  const { width, height } = room;
  if (inBody(room, touch)) {
    const phone = shortSide({ width, height: height - 32 }, shape, kind) * bodyOf(shape, kind).width;
    return !own && width >= WIDE && height >= HIGH && width - phone >= COLUMNS ? "cols" : "bar";
  }
  if (height - Math.min(height, width / shape) >= LINE) return "under";
  return width - Math.min(width, height * shape) >= EDGE ? "beside" : "only";
}

/** For the window as it is, and again when it changes. */
export function useLayout(shape: number, kind: Platform): { layout: Layout; held: boolean } {
  const look = () => layoutOf({ width: window.innerWidth, height: window.innerHeight }, shape, kind, { own: isOwnWindow(), touch: isPhone() });
  const [layout, setLayout] = React.useState(look);
  const now = React.useRef(look);
  now.current = look;
  React.useLayoutEffect(() => {
    const changed = () => setLayout(now.current());
    changed();
    window.addEventListener("resize", changed);
    return () => window.removeEventListener("resize", changed);
  }, [shape, kind]);
  return { layout, held: layout === "cols" || layout === "bar" };
}
