import type { Platform } from "@/lib/platform";

/**
 * The body of a phone around its picture, on a computer and on a tablet. One place for its measures: the drawing
 * (app/demo/body.tsx, design/open-phone.css), the window of its own (own-window.ts) and the page around it
 * (phone-layout.ts) all count with them.
 */

export interface Size {
  width: number;
  height: number;
}

/** All in parts of the shorter side of the picture, so that they turn with it. */
interface Body {
  /** Left and right of an upright picture. */
  side: number;
  top: number;
  bottom: number;
  /** How round the picture's own corners are. */
  corner: number;
  /** And those of the body, where they are not around the picture's. */
  round?: number;
}

/** Whose body it is. A tablet is an Android, too, and has another one. So have the iPhones that are no usual ones: a small one with a Home button, a large one and an iPad. */
export type Frame = Platform | "tablet" | "ios-small" | "ios-large" | "ios-tablet";

export const BODIES: Record<Frame, Body> = {
  // The same all around, and round corners: 62 of 402 points. Its picture has the island in it.
  ios: { side: 0.037, top: 0.037, bottom: 0.037, corner: 0.154 },
  // More above and below. Its picture has corners, and no place for a camera: that is in the body.
  android: { side: 0.034, top: 0.09, bottom: 0.062, corner: 0.045 },
  // The same all around, so wide that a thumb has room there. The camera is in it.
  tablet: { side: 0.05, top: 0.05, bottom: 0.05, corner: 0.022 },
  // An iPhone with a Home button: its picture has corners, and above and below it is as much as the button needs.
  "ios-small": { side: 0.075, top: 0.294, bottom: 0.294, corner: 0, round: 0.18 },
  // The corners of the usual one, in a wider picture.
  "ios-large": { side: 0.037, top: 0.037, bottom: 0.037, corner: 0.141 },
  // The same all around. Its camera is in the middle of the long side.
  "ios-tablet": { side: 0.068, top: 0.068, bottom: 0.068, corner: 0.03 },
};

/**
 * A tablet is wider for its height than each phone: 16 to 10, where the widest phone has 16 to 9. An iPad is wider still, and an iPhone with
 * a Home button has 16 to 9. The picture says that, so nobody else has to. Only a large iPhone has the shape of a usual one: its size says it.
 */
export function frameOf(shape: number, kind: Platform, size?: string): Frame {
  const long = Math.max(shape, 1 / shape);
  if (kind === "android") return long < 1.7 ? "tablet" : kind;
  if (long < 1.7) return "ios-tablet";
  if (long < 1.95) return "ios-small";
  return size === "large" ? "ios-large" : kind;
}

/** The whole phone, where the shorter side of its picture is 1. */
export function bodyOf(shape: number, kind: Platform): Size {
  const { side, top, bottom } = BODIES[frameOf(shape, kind)];
  const across = 1 + 2 * side;
  const along = Math.max(shape, 1 / shape) + top + bottom;
  return shape > 1 ? { width: along, height: across } : { width: across, height: along };
}

/** The shorter side of the picture, where the whole phone is as large as this room lets it be. */
export function shortSide(room: Size, shape: number, kind: Platform): number {
  const body = bodyOf(shape, kind);
  return Math.max(0, Math.min(room.width / body.width, room.height / body.height));
}

/** Around the phone, in rem: what stays free. As in design/open-phone.css. */
const FREE = { top: 0.25, side: 1, bottom: 1 };
/** From this width on, in rem, the bar above it has all in one row. Else the name and the button that pauses have a row of their own. */
const ONE_ROW = 40;
export const oneRow = (rems: number): boolean => rems >= ONE_ROW;
/** The height of the bar, in rem, where the page is so wide. */
export const barOf = (rems: number): number => (oneRow(rems) ? 3.5 : 6.5);
/** So wide the bar has to be for all that belongs above an iPhone. */
export const LEAST = 22.5;

/** What of a page with the bar is left for the phone. `rem` in px. */
export const belowBar = ({ width, height }: Size, rem: number): Size => ({
  width: width - 2 * FREE.side * rem,
  height: height - (barOf(width / rem) + FREE.top + FREE.bottom) * rem,
});

/** The page around a phone of this size, with nothing left over. */
export function around(side: number, shape: number, kind: Platform, rem: number): Size {
  const body = bodyOf(shape, kind);
  const up = (v: number) => Math.ceil(v - 0.01); // 800.0000001 is 800
  const width = up(Math.max(LEAST * rem, side * body.width + 2 * FREE.side * rem));
  return { width, height: up(side * body.height + (barOf(width / rem) + FREE.top + FREE.bottom) * rem) };
}

/** The largest such page in this room. `most`: so long is the shorter side of the picture at most. */
export function largest(room: Size, shape: number, kind: Platform, rem: number, most = Infinity): Size {
  const fits = (width: number) => around(Math.min(most, shortSide(belowBar({ ...room, width }, rem), shape, kind)), shape, kind, rem);
  const first = fits(room.width);
  // The phone may be narrower than its room by so much that its bar needs a second row.
  const { width, height } = first.height > room.height ? fits(Math.min(room.width, (ONE_ROW - 1) * rem)) : first;
  return { width: Math.min(width, Math.floor(room.width)), height: Math.min(height, Math.floor(room.height)) };
}

/** One rem in px. It is larger for whoever has made the letters larger. */
export const remOf = (): number => parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
