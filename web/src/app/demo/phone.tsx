"use client";

import * as React from "react";

import { Fingers, other, type Point } from "@/lib/demo/fingers";
import { KeyFinger } from "@/lib/demo/key-finger";
import { isLost, keyMessage, textMessages, type ToServer } from "@/lib/demo/protocol";
import { cn } from "@/lib/utils";

import { measures, Shell, systemOf, useHeld } from "./body";

interface Props {
  /** On the canvas while the pictures come directly (screen.ts). */
  video: React.Ref<HTMLVideoElement>;
  /** Around the picture (edges.ts). */
  edges: React.Ref<HTMLCanvasElement>;
  app: string;
  tell(m: ToServer): void;
  /** There is a picture. */
  shown: boolean;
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
  /** He has typed a letter that cannot reach the app from here. */
  onLost(): void;
  /** Escape, twice in a row: he wants the keys back. The phone still gets the first one. */
  onLeave?(): void;
}

/** So soon after the first Escape the second one is meant for the page. */
const TWICE = 600;

/** So often the relay hears that the point of the keys moves: that is no touch, but he is there. */
const STAY_EVERY = 10_000;

/** The screen of the phone. */
export const Phone = React.forwardRef<HTMLCanvasElement, Props>(function Phone({ video, edges, app, tell, shown, opens, locked, two, keys, keysHelp, onLost, onLeave }, ref) {
  const own = React.useRef<HTMLCanvasElement>(null);
  React.useImperativeHandle(ref, () => own.current!, []);
  const surface = React.useRef<HTMLDivElement>(null);
  const help = React.useId();
  const [pair, setPair] = React.useState<Point[]>([]);
  const [point, setPoint] = React.useState<Point>({ x: 0.5, y: 0.5 });
  const tabbed = useTabbed();
  const held = useHeld();
  const escaped = React.useRef(-TWICE);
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
  // What is pasted goes to whatever has the focus, or where a text is marked. That is often not the picture: whoever has
  // opened the menu has the focus on its button. So the whole page listens. `beforepaste` is for Safari, which asks first.
  React.useEffect(() => {
    if (!shown || locked) return;
    const elsewhere = ({ target }: Event) => (target instanceof Element && target.closest("input, textarea")) || document.querySelector("dialog[open]");
    const before = (e: Event) => void (elsewhere(e) || e.preventDefault());
    const paste = (e: ClipboardEvent) => void (elsewhere(e) || textMessages(e.clipboardData?.getData("text") ?? "").forEach(tell));
    document.addEventListener("beforepaste", before);
    document.addEventListener("paste", paste);
    return () => {
      document.removeEventListener("beforepaste", before);
      document.removeEventListener("paste", paste);
    };
  }, [shown, locked, tell]);
  // Then the browser does nothing of its own with a touch: no loading anew, no zoom, no marked text,
  // no menu, no page before. React listens in a way that cannot forbid it.
  React.useEffect(() => {
    const { current } = surface;
    if (!current) return;
    const ours = (e: TouchEvent) => e.preventDefault();
    current.addEventListener("touchstart", ours, { passive: false });
    return () => current.removeEventListener("touchstart", ours);
  }, []);

  const marks = pair.length > 0 ? pair : keys ? (two ? [point, other(point)] : [point]) : [];
  const pointer: React.DOMAttributes<HTMLElement> = {
    onPointerDown: (e) => {
      if (e.button !== 0) return;
      e.currentTarget.setPointerCapture(e.pointerId);
      own.current!.focus({ preventScroll: true });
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
        data-tabbed={tabbed || undefined}
        className={cn(
          "block h-full w-full cursor-pointer touch-none select-none outline-none",
          tabbed && "focus-visible:ring-4 focus-visible:ring-inset focus-visible:ring-ring",
        )}
        onKeyDown={(e) => {
          // Alone it would open the menu of some browsers. Here it is for two fingers.
          if (e.key === "Alt") return e.preventDefault();
          if (e.key === "Escape" && onLeave) {
            const again = e.timeStamp - escaped.current < TWICE;
            escaped.current = again ? -TWICE : e.timeStamp;
            if (again) {
              e.preventDefault();
              return onLeave();
            }
          }
          if (!locked && isLost(e.nativeEvent)) onLost();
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
      />
      {/* Never quite unseen: browsers do not start such a video, and do not say when its first picture is there. */}
      <video
        ref={video}
        muted
        playsInline
        aria-hidden="true"
        className="pointer-events-none absolute inset-0 h-full w-full object-fill opacity-[0.01]"
      />
      {marks.map((p, i) => (
        <Finger key={i} at={p} />
      ))}
      <p id={help} className="sr-only">
        A live picture of the app. A screen reader cannot read what is in it. Press Tab to leave the screen.
        {!keys && " Keys you press go to the app. To tap and swipe with keys, press the “Tap with keys” button in the menu."}
      </p>
    </>
  );

  // The box around the picture has its shape, and is as large as the screen of the visitor lets it. On a mobile a finger may
  // come from beside it: the picture goes to the edge of the glass. In its body only the picture itself is touched, all of it:
  // its corners are round to the eye, and the box around them still takes what is pressed there.
  // Both ways it is the same canvas in the same place of the tree, so that it lives on when the page changes its size.
  return (
    <div ref={surface} data-glass="" data-held={held && systemOf(held)} className={cn("absolute inset-0 touch-none", !held && "bg-black")} {...(held ? undefined : pointer)}>
      <canvas ref={edges} aria-hidden="true" className={held ? "hidden" : "absolute inset-0 h-full w-full"} />
      <div className={held ? "op-body" : "absolute inset-0 m-auto aspect-[var(--shape,0.46)] w-[min(100cqw,calc(100cqh*var(--shape,0.46)))]"} style={held && measures(held)}>
        {held ? <Shell kind={held} onHome={() => locked || tell({ t: "button", name: "home" })} /> : null}
        <div className={held ? "op-glass" : "absolute inset-0"} {...(held ? pointer : undefined)}>
          {screen}
        </div>
      </div>
    </div>
  );
});

/** Shows where a finger is while one pointer is two, or where the point of the keys is. */
function Finger({ at }: { at: Point }) {
  const place = (part: number) => `${part * 100}%`;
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
