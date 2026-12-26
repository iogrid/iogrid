/** Where the one button is that lies on the screen while the app fills it. All in CSS px. */

export interface Size {
  width: number;
  height: number;
}

/** The middle of the button. */
export interface Spot {
  x: number;
  y: number;
}

/** A stripe beside the picture that is so wide holds the button. */
const FITS = 28;
/** And no farther from the picture than this: on a wide screen nobody would find it. */
const FROM_PICTURE = 40;
/** From the edge of the screen to the middle of the button. */
const FROM_EDGE = 20;
/** The corners of phones are round: so far from the side, the lowest line is seen on each of them. */
const FROM_CORNER = 64;
/** Half of the lowest 34 points of an iPhone, where iOS keeps the buttons of an app away. Android has its own bar there. */
const LOWEST = 17;

/**
 * Where it rests before somebody moves it: over nothing that belongs to the app. That is a stripe
 * beside or below the picture. Where the picture leaves none, it is the lowest line of the screen.
 */
export function restsAt(room: Size, shape: number): Spot {
  const beside = (room.width - Math.min(room.width, room.height * shape)) / 2;
  const below = (room.height - Math.min(room.height, room.width / shape)) / 2;
  if (beside >= FITS) return { x: room.width - Math.max(beside / 2, beside - FROM_PICTURE), y: room.height * 0.6 };
  if (below >= FITS) return { x: room.width - FROM_CORNER, y: room.height - below / 2 };
  return { x: room.width - FROM_CORNER, y: room.height - LOWEST };
}

/** From the middle of the button to where a finger still presses it. */
const REACH = 18;

/** While the phone shows its keyboard: on none of its keys, but at the side of what the keyboard leaves of the picture. */
export function aboveKeys(at: Spot, room: Size, shape: number): Spot {
  const width = Math.min(room.width, room.height * shape);
  const height = width / shape;
  const left = (room.width - width) / 2;
  const top = (room.height - height) / 2;
  /** So much of the picture is seen above it. A phone on its side has less. */
  const free = height * (shape < 1 ? 0.55 : 0.4);
  const { x, y } = at;
  if (x + REACH <= left || x - REACH >= left + width || y - REACH >= top + height || y + REACH <= top + free) return at;
  return { x: x < room.width / 2 ? left + FROM_EDGE : left + width - FROM_EDGE, y: top + free / 2 };
}

/** Where somebody lets it go, it goes on to the nearest edge. */
export function snaps({ x, y }: Spot, { width, height }: Size): Spot {
  const inside = (v: number, all: number) => Math.min(Math.max(v, FROM_EDGE), Math.max(all - FROM_EDGE, FROM_EDGE));
  const at = { x: inside(x, width), y: inside(y, height) };
  const nearest = Math.min(at.x, width - at.x, at.y, height - at.y);
  if (nearest === at.x) return { ...at, x: FROM_EDGE };
  if (nearest === width - at.x) return { ...at, x: width - FROM_EDGE };
  return { ...at, y: nearest === at.y ? FROM_EDGE : height - FROM_EDGE };
}
