"use client";

import * as React from "react";

import { restsAt, snaps, type Spot } from "@/lib/demo/dot";
import { clock } from "@/lib/demo/words";
import { cn } from "@/lib/utils";

/** A finger that goes so far moves the button, and does not press it. */
const A_DRAG = 6;

interface Props {
  /** Width by height of the picture. */
  shape: number;
  /** The last seconds of the demo. */
  last?: number;
  /** Where somebody has put it. */
  spot?: Spot;
  onSpot(spot: Spot): void;
  onOpen(): void;
}

/** The only thing of ours on the screen while the app fills it. It opens the menu. */
export function Dot({ shape, last, spot, onSpot, onOpen }: Props) {
  const room = useRoom();
  const [drag, setDrag] = React.useState<Spot>();
  const from = React.useRef<Spot>();
  const dragged = React.useRef(false);
  const at = drag ?? (spot ? snaps(spot, room) : restsAt(room, shape));
  const drop = () => {
    from.current = undefined;
    if (!drag) return;
    onSpot(snaps(drag, room));
    setDrag(undefined);
  };
  return (
    <button
      type="button"
      aria-haspopup="dialog"
      aria-label={last === undefined ? "Menu" : `${clock(last)} left. Menu`}
      style={{ left: at.x, top: at.y }}
      className="absolute flex h-9 min-w-9 -translate-x-1/2 -translate-y-1/2 touch-none items-center justify-center rounded-full outline-none focus-visible:ring-4 focus-visible:ring-ring"
      onPointerDown={(e) => {
        from.current = { x: e.clientX, y: e.clientY };
        dragged.current = false;
        e.currentTarget.setPointerCapture(e.pointerId);
      }}
      onPointerMove={(e) => {
        const { current } = from;
        if (!current) return;
        if (!dragged.current && Math.hypot(e.clientX - current.x, e.clientY - current.y) < A_DRAG) return;
        dragged.current = true;
        setDrag({ x: e.clientX, y: e.clientY });
      }}
      onPointerUp={drop}
      onPointerCancel={drop}
      onContextMenu={(e) => e.preventDefault()}
      onClick={() => {
        if (dragged.current) dragged.current = false;
        else onOpen();
      }}
    >
      {/* Light and dark together, so that it is seen on every picture. */}
      <span
        aria-hidden="true"
        className={cn(
          "flex h-6 min-w-6 items-center justify-center rounded-full border-2 border-white/80 text-xs font-semibold tabular-nums text-white shadow-[0_0_0_1px_rgb(0_0_0/0.35)]",
          last === undefined ? "bg-black/35" : "bg-black/80 px-2",
        )}
      >
        {last !== undefined && clock(last)}
      </span>
    </button>
  );
}

/** What is seen of the page. It changes when a browser shows or hides its bars. */
function useRoom() {
  const [room, setRoom] = React.useState({ width: window.innerWidth, height: window.innerHeight });
  React.useEffect(() => {
    const look = () => setRoom({ width: window.innerWidth, height: window.innerHeight });
    window.addEventListener("resize", look);
    return () => window.removeEventListener("resize", look);
  }, []);
  return room;
}
