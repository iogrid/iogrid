import type { ToServer } from "./protocol";

export interface Point {
  x: number;
  y: number;
}

/** The place on the other side of the middle. */
export const other = ({ x, y }: Point): Point => ({ x: 1 - x, y: 1 - y });

/** What is needed of a PointerEvent. */
export type Pointer = Pick<PointerEvent, "pointerId" | "clientX" | "clientY" | "altKey">;

/**
 * So long a finger that moves waits for the next message, in ms. One is as fast as the picture
 * of the screen it is on, two are together below the 120 messages a second of the contract.
 */
const ONE_EVERY = 16;
const TWO_EVERY = 20;

/** So far beside the picture a finger still means its edge, in px. */
const BESIDE = 8;
/** So far a finger moves before it is no tap any more, in px. */
const PULLS = 10;

interface Down {
  ids: (0 | 1)[];
  at: Point;
  sent: number;
  later?: ReturnType<typeof setTimeout>;
}

/**
 * Mouse, pen and fingers as the touches of an iPhone. It has two fingers at most. With one
 * pointer the second finger is where the first one is on the other side of the middle,
 * while Alt (Option on a Mac) is held or `two` is set: as in Apple's simulator.
 */
export class Fingers {
  /** Two fingers with one pointer, without a key. */
  two = false;
  /** The picture is an old one, and what is touched there would happen in the next one. So no finger goes down. */
  off = false;
  private down = new Map<number, Down>();
  /** Fingers that went down beside the picture, and where. */
  private beside = new Map<number, Pointer>();

  constructor(
    private readonly place: () => DOMRect,
    private readonly send: (m: ToServer) => void,
    /** Where both fingers are while one pointer is two, to show them. */
    private readonly pair: (at: Point[]) => void = () => {},
  ) {}

  press(e: Pointer): void {
    if (this.off || this.down.has(e.pointerId)) return;
    const r = this.place();
    const off = Math.max(r.left - e.clientX, e.clientX - r.right, r.top - e.clientY, e.clientY - r.bottom);
    if (off <= BESIDE) return this.begin(e);
    // A tap there must not press what the app has at its edge. A pull from there is one from the edge.
    this.beside.set(e.pointerId, { pointerId: e.pointerId, clientX: e.clientX, clientY: e.clientY, altKey: e.altKey });
  }

  private begin(e: Pointer): void {
    const used = [...this.down.values()].flatMap((f) => f.ids);
    const both = (e.altKey || this.two) && used.length === 0;
    const free = ([0, 1] as const).filter((id) => !used.includes(id));
    if (free.length === 0) return; // a third finger
    const f: Down = { ids: both ? free : free.slice(0, 1), at: this.at(e), sent: performance.now() };
    this.down.set(e.pointerId, f);
    this.tell("down", f);
  }

  move(e: Pointer): void {
    const from = this.beside.get(e.pointerId);
    if (from && Math.hypot(e.clientX - from.clientX, e.clientY - from.clientY) > PULLS) {
      this.beside.delete(e.pointerId);
      this.begin(from);
    }
    const f = this.down.get(e.pointerId);
    if (!f) return;
    f.at = this.at(e);
    if (f.later) return;
    const every = f.ids.length + this.down.size > 2 ? TWO_EVERY : ONE_EVERY;
    const wait = f.sent + every - performance.now();
    if (wait <= 0) this.moved(f);
    // A finger that stops says nothing more. The app must still see where it stopped.
    else f.later = setTimeout(() => this.moved(f), wait);
  }

  private moved(f: Down): void {
    f.later = undefined;
    f.sent = performance.now();
    this.tell("move", f);
  }

  lift(e: Pick<PointerEvent, "pointerId">): void {
    this.beside.delete(e.pointerId);
    const f = this.down.get(e.pointerId);
    if (!f) return;
    this.down.delete(e.pointerId);
    clearTimeout(f.later);
    this.tell("up", f);
  }

  /** All fingers go up, for example because the window is left. */
  liftAll(): void {
    this.beside.clear();
    for (const pointerId of [...this.down.keys()]) this.lift({ pointerId });
  }

  private at(e: Pointer): Point {
    const r = this.place();
    const part = (v: number) => Math.min(Math.max(v, 0), 1);
    return { x: part((e.clientX - r.left) / r.width), y: part((e.clientY - r.top) / r.height) };
  }

  private tell(phase: "down" | "move" | "up", f: { ids: (0 | 1)[]; at: Point }): void {
    const at = f.ids.map((_, i) => (i === 0 ? f.at : other(f.at)));
    f.ids.forEach((id, i) => this.send({ t: "touch", phase, ...at[i]!, id }));
    if (at.length === 2) this.pair(phase === "up" ? [] : at);
  }
}
