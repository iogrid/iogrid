import type { Fingers, Point } from "./fingers";

/** Its number among the pointers. The browser gives none below 0 to a mouse or a finger. */
const POINTER = -1;

/** A step is this part of the shorter side: 10 points on an iPhone, whose buttons are 44 or more. */
const STEP = 1 / 40;
/** While an arrow key is held down. */
const LONG_STEP = 1 / 20;

/** So much of the picture a swipe goes over: more than half, so that a page turns. */
const SWIPE = 0.6;
const SWIPE_MOVES = 10;
/** Then the finger rests before it goes up. Else a list would run on, past what was not read yet. */
const SWIPE_RESTS = 4;
const SWIPE_EVERY = 25;

const WAYS: Record<string, Point> = {
  "arrow-up": { x: 0, y: -1 },
  "arrow-down": { x: 0, y: 1 },
  "arrow-left": { x: -1, y: 0 },
  "arrow-right": { x: 1, y: 0 },
};

const inside = (v: number) => Math.min(Math.max(v, 0), 1);

/**
 * A finger for whoever has no mouse and cannot touch (WCAG 2.1.1). The arrow keys move a
 * point over the picture. Enter is the finger there: it is down for as long as the key is,
 * so it taps, holds and, with the arrows, pulls. Shift and an arrow swipe.
 */
export class KeyFinger {
  private at: Point = { x: 0.5, y: 0.5 };
  private swiping?: ReturnType<typeof setInterval>;

  constructor(
    private readonly place: () => DOMRect,
    private readonly fingers: Fingers,
    private readonly moved: (at: Point) => void,
  ) {}

  /** `key` is the name in the messages. It returns false for a key that is not for the finger. */
  press(key: string, { shiftKey, repeat }: { shiftKey: boolean; repeat: boolean }): boolean {
    const way = WAYS[key];
    if (!way && key !== "enter") return false;
    if (this.swiping !== undefined) return true; // one after the other
    if (!way) {
      if (!repeat) this.fingers.press(this.pointer(this.at));
    } else if (shiftKey) {
      this.swipe(way);
    } else {
      const { width, height } = this.place();
      const step = Math.min(width, height) * (repeat ? LONG_STEP : STEP);
      this.at = { x: inside(this.at.x + (way.x * step) / width), y: inside(this.at.y + (way.y * step) / height) };
      this.fingers.move(this.pointer(this.at));
      this.moved(this.at);
    }
    return true;
  }

  /** Enter has gone up. */
  lift(): void {
    if (this.swiping === undefined) this.fingers.lift({ pointerId: POINTER });
  }

  /** The keys go somewhere else now. */
  stop(): void {
    clearInterval(this.swiping);
    this.swiping = undefined;
    this.lift();
  }

  private swipe(way: Point): void {
    // From the point on. Where the picture ends too early for that, it begins further back.
    const begin = (at: number, by: number) => (by < 0 ? Math.max(at, SWIPE) : by > 0 ? Math.min(at, 1 - SWIPE) : at);
    const from = { x: begin(this.at.x, way.x), y: begin(this.at.y, way.y) };
    this.fingers.press(this.pointer(from));
    let n = 0;
    this.swiping = setInterval(() => {
      if (++n > SWIPE_MOVES + SWIPE_RESTS) return this.stop();
      const part = (Math.min(n, SWIPE_MOVES) / SWIPE_MOVES) * SWIPE;
      this.fingers.move(this.pointer({ x: from.x + way.x * part, y: from.y + way.y * part }));
    }, SWIPE_EVERY);
  }

  private pointer({ x, y }: Point) {
    const r = this.place();
    return { pointerId: POINTER, clientX: r.left + x * r.width, clientY: r.top + y * r.height, altKey: false };
  }
}
