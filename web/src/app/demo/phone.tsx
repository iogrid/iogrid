"use client";

import * as React from "react";

import { Fingers, other, type Point } from "@/lib/demo/fingers";
import { KeyFinger } from "@/lib/demo/key-finger";
import { keyMessage, textMessages, type ToServer } from "@/lib/demo/protocol";
import { cn } from "@/lib/utils";

interface Props {
  /** On the canvas while the pictures come directly (screen.ts). */
  video: React.Ref<HTMLVideoElement>;
  /** Around the picture, where the phone fills the screen (edges.ts). Without it the phone stands in a frame on the page. */
  edges?: React.Ref<HTMLCanvasElement>;
  app: string;
  tell(m: ToServer): void;
  /** The app is not there yet, and the picture is the old one. */
  opens: boolean;
  /** The phone cannot be reached: the keys too are for nothing. */
  locked: boolean;
  /** One pointer is two fingers. */
  two: boolean;
  /** The arrow keys and Enter are a finger. */
  keys: boolean;
  /** The id of the text that says so. */
  keysHelp: string;
}

/** So often the relay hears that the point of the keys moves: that is no touch, but he is there. */
const STAY_EVERY = 10_000;

/** The screen of the phone. */
export const Phone = React.forwardRef<HTMLCanvasElement, Props>(function Phone({ video, edges, app, tell, opens, locked, two, keys, keysHelp }, ref) {
  const own = React.useRef<HTMLCanvasElement>(null);
  React.useImperativeHandle(ref, () => own.current!);
  const surface = React.useRef<HTMLDivElement>(null);
  const full = edges !== undefined;
  const help = React.useId();
  const [pair, setPair] = React.useState<Point[]>([]);
  const [point, setPoint] = React.useState<Point>({ x: 0.5, y: 0.5 });
  const tabbed = useTabbed();
  const { fingers, keyFinger } = React.useMemo(() => {
    const place = () => own.current!.getBoundingClientRect();
    const fingers = new Fingers(place, tell, setPair);
    let told = 0;
    const moved = (at: Point) => {
      setPoint(at);
      if (Date.now() - told < STAY_EVERY) return;
      told = Date.now();
      tell({ t: "stay" });
    };
    return { fingers, keyFinger: new KeyFinger(place, fingers, moved) };
  }, [tell]);
  fingers.two = two;
  const off = opens || locked;
  fingers.off = off;

  React.useEffect(() => {
    const leave = () => fingers.liftAll();
    window.addEventListener("blur", leave);
    return () => {
      window.removeEventListener("blur", leave);
      keyFinger.stop();
    };
  }, [fingers, keyFinger]);
  React.useEffect(() => {
    if (off) fingers.liftAll();
  }, [off, fingers]);
  // Then the browser does nothing of its own with a touch: no loading anew, no zoom, no marked text,
  // no menu, no page before. React listens in a way that cannot forbid it.
  React.useEffect(() => {
    const { current } = surface;
    if (!full || !current) return;
    const ours = (e: TouchEvent) => e.preventDefault();
    current.addEventListener("touchstart", ours, { passive: false });
    return () => current.removeEventListener("touchstart", ours);
  }, [full]);

  const marks = pair.length > 0 ? pair : keys ? (two ? [point, other(point)] : [point]) : [];
  const pointer: React.DOMAttributes<HTMLElement> = {
    onPointerDown: (e) => {
      if (e.button !== 0) return;
      e.currentTarget.setPointerCapture(e.pointerId);
      if (full) own.current!.focus({ preventScroll: true });
      fingers.press(e);
    },
    onPointerMove: (e) => fingers.move(e),
    onPointerUp: (e) => fingers.lift(e),
    onPointerCancel: (e) => fingers.lift(e),
    onLostPointerCapture: (e) => fingers.lift(e),
    onContextMenu: (e) => e.preventDefault(),
  };

  const screen = (
    <>
      <canvas
        ref={own}
        tabIndex={0}
        role="application"
        aria-label={`Screen of ${app}`}
        aria-describedby={`${help} ${keysHelp}`}
        className={cn(
          "block cursor-pointer touch-none select-none outline-none",
          full
            ? ["h-full w-full", tabbed && "focus-visible:ring-4 focus-visible:ring-inset focus-visible:ring-ring"]
            : "h-auto max-h-[max(16rem,calc(100dvh-17rem))] w-auto max-w-full rounded-[1.75rem] focus-visible:ring-4 focus-visible:ring-ring lg:max-h-[max(20rem,calc(100dvh-11rem))]",
        )}
        {...(!full && pointer)}
        onKeyDown={(e) => {
          // Alone it would open the menu of some browsers. Here it is for two fingers.
          if (e.key === "Alt") return e.preventDefault();
          const m = keyMessage(e.nativeEvent);
          if (!m) return;
          e.preventDefault();
          if (locked) return;
          if (!(keys && m.t === "key" && keyFinger.press(m.key, e))) tell(m);
        }}
        onKeyUp={(e) => {
          if (e.key === "Enter") keyFinger.lift();
        }}
        onBlur={() => keyFinger.stop()}
        onPaste={(e) => !locked && textMessages(e.clipboardData.getData("text")).forEach(tell)}
      />
      {/* Never quite unseen: browsers do not start such a video, and do not say when its first picture is there. */}
      <video
        ref={video}
        muted
        playsInline
        aria-hidden="true"
        className={cn(
          "pointer-events-none absolute object-fill opacity-[0.01]",
          full ? "inset-0 h-full w-full" : "left-2.5 top-2.5 h-[calc(100%-1.25rem)] w-[calc(100%-1.25rem)] rounded-[1.75rem]",
        )}
      />
      {marks.map((p, i) => (
        <Finger key={i} at={p} frame={full ? "0rem" : "0.625rem"} />
      ))}
      <p id={help} className="sr-only">
        A live picture of the app. A screen reader cannot read what is in it. Press Tab to leave the screen.
        {!keys && ` Keys you press go to the app. To tap and swipe with keys, press the “Tap with keys” button ${full ? "in the menu" : "after the screen"}.`}
      </p>
    </>
  );

  if (!full) return <div className="relative rounded-[2.25rem] border border-border bg-neutral-900 p-2.5">{screen}</div>;
  // The box around the picture has its shape, and is as large as the screen of the visitor lets it.
  return (
    <div ref={surface} className="absolute inset-0 touch-none bg-black" {...pointer}>
      <canvas ref={edges} aria-hidden="true" className="absolute inset-0 h-full w-full" />
      <div className="absolute inset-0 m-auto aspect-[var(--shape,0.46)] w-[min(100cqw,calc(100cqh*var(--shape,0.46)))]">{screen}</div>
    </div>
  );
});

/** Shows where a finger is while one pointer is two, or where the point of the keys is. */
function Finger({ at, frame }: { at: Point; frame: string }) {
  const place = (part: number) => `calc(${frame} + ${part} * (100% - 2 * ${frame}))`;
  return (
    <span
      aria-hidden="true"
      style={{ left: place(at.x), top: place(at.y) }}
      className="pointer-events-none absolute -ml-4 -mt-4 h-8 w-8 rounded-full border-2 border-white bg-neutral-900/50"
    />
  );
}

/**
 * Somebody goes through the page with the Tab key. The picture gets the focus by itself, and a
 * browser that has seen no touch yet would draw a ring around it for everybody.
 */
function useTabbed(): boolean {
  const [tabbed, setTabbed] = React.useState(false);
  React.useEffect(() => {
    const key = (e: KeyboardEvent) => e.key === "Tab" && setTabbed(true);
    window.addEventListener("keydown", key, true);
    return () => window.removeEventListener("keydown", key, true);
  }, []);
  return tabbed;
}
