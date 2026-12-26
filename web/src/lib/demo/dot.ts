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
/** The corners of phones are round: so far from the side, the button below the picture is seen on each of them. */
const FROM_CORNER = 64;
/**
 * So much of the width in the lowest line. There an iPhone has nothing but its line in the middle, and with the
 * keyboard the smiley at the left end and the microphone at the right one. We are not told when the keyboard is
 * there, so the button rests where it lies on no key at all.
 */
const BESIDE_THE_MICROPHONE = 0.75;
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
  return { x: room.width * BESIDE_THE_MICROPHONE, y: room.height - LOWEST };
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
