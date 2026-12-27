"use client";

import * as React from "react";

import {
  AddSign,
  BackSign,
  CrossSign,
  FingersSign,
  FullSign,
  HomeSign,
  KeyboardSign,
  KeysSign,
  LinkSign,
  MoreSign,
  MoveSign,
  PasteSign,
  RestartSign,
  TurnSign,
  type Icon,
} from "@/design/icons";
import { barOf, oneRow, remOf } from "@/lib/demo/body";
import { isPhone } from "@/lib/demo/calls";
import { goFull, leaveFull, mayBeFull } from "@/lib/demo/full-screen";
import { isOwnWindow } from "@/lib/demo/own-window";
import type { DemoState } from "@/lib/demo/protocol";
import { useVoice } from "@/lib/demo/voice";
import type { Route } from "@/lib/demo/ways";
import { FORGOTTEN_LOCK, NOT_IN_THE_ANDROID_PHONE } from "@/lib/demo/words";

import type { useView, ViewProps } from "./use-view";

/**
 * All that one can do with an open phone beside touching it, for a visitor and for its owner: a sign and one or two
 * words. A sentence about it is there for whoever rests the mouse on it, or has it read aloud, and in nobody's way.
 */
export interface Control {
  icon: Icon;
  name: string;
  line: string;
  /** It leads to another page, beside this one. */
  href?: string;
  /** It stays on until it is pressed again. */
  on?: boolean;
  /** Not now. */
  off?: boolean;
  onClick?(): void;
}

export interface Controls {
  /** In the order in which they stand everywhere. */
  first: Control[];
  /** For few. They lie behind "More". */
  seldom: Control[];
}

interface Around {
  /** The small round button lies on the picture. */
  dot: boolean;
  /** Where one more app comes onto this phone. */
  add?: string;
}

const LINES = { home: "Its home screen, with all its apps.", back: "To the page before, in the app." };

export function controlsOf({ locked: off, two, keys, onTwo, onKeys, onRestart }: ViewProps, view: ReturnType<typeof useView>, { dot, add }: Around): Controls {
  const { full, whole, pages, buttons, push, turn, move, type, paste, chosen, link } = view;
  const touch = isPhone();
  const keyboard: Control = {
    icon: KeyboardSign,
    name: "Keyboard",
    line: touch ? "Your own keyboard, for long texts or your own language." : "A field to write in, for long texts or languages such as Chinese.",
    onClick: () => type("type"),
  };
  const some = (...all: (Control | false | undefined)[]) => all.filter((c): c is Control => !!c);
  return {
    first: some(
      buttons.includes("home") && { icon: HomeSign, name: "Home", line: LINES.home, off, onClick: chosen(() => push("home")) },
      buttons.includes("back") && { icon: BackSign, name: "Back", line: LINES.back, off, onClick: chosen(() => push("back")) },
      { icon: TurnSign, name: "Turn", line: "Turns the phone. Some apps stay upright.", off, onClick: chosen(turn) },
      // A computer has one. There the field is for few.
      touch && keyboard,
      { icon: PasteSign, name: "Paste", line: "Types what you have copied on this device. Tap a text field in the app first.", off, onClick: () => void paste() },
      {
        icon: LinkSign,
        name: "Open link",
        line: pages ? "A web page, or a link of one of your apps." : "For apps with links of their own, to sign in, pay or connect.",
        off,
        onClick: () => link.current!.showModal(),
      },
      add !== undefined && { icon: AddSign, name: "Add app", line: "It is on the phone the next time you open it.", href: add },
      mayBeFull() &&
        (touch
          ? !full && { icon: FullSign, name: "Full screen", line: "Hides the browser around the phone.", onClick: chosen(() => void goFull()) }
          : { icon: FullSign, name: "Full screen", line: full ? "Back to the window." : "Hides all else around the phone.", on: full, onClick: chosen(() => void (full ? leaveFull() : goFull())) }),
      // An app that ends shows the home screen, and is opened again there.
      !whole && { icon: RestartSign, name: "Restart app", line: "If the app hangs or has closed.", off, onClick: chosen(onRestart) },
    ),
    seldom: some(
      !touch && keyboard,
      {
        icon: FingersSign,
        name: "Two fingers",
        line: `One pointer is two fingers, to make things larger or smaller.${touch ? "" : " Or hold Alt (Option on a Mac)."}`,
        on: two,
        onClick: chosen(() => onTwo(!two)),
      },
      { icon: KeysSign, name: "Tap with keys", line: "The arrow keys move a point, Enter taps, and Shift with an arrow key swipes.", on: keys, onClick: chosen(() => onKeys(!keys)) },
      dot && { icon: MoveSign, name: "Move button", line: "The menu button goes to the other side. You can also drag it.", onClick: chosen(move) },
    ),
  };
}

/** One of them. `then` comes before what it does. */
function Tile({ icon: Sign, name, line, href, on, off, onClick, then, ...more }: Control & { then?(): void } & React.AriaAttributes) {
  const id = React.useId();
  const inside = (
    <>
      <span className="op-sign">
        <Sign />
      </span>
      <span className="op-word">{name}</span>
    </>
  );
  return (
    <li>
      {href === undefined ? (
        <button
          type="button"
          className="op-tile"
          disabled={off}
          aria-pressed={on}
          aria-describedby={id}
          title={line}
          {...more}
          onClick={() => {
            then?.();
            onClick!();
          }}
        >
          {inside}
        </button>
      ) : (
        <a className="op-tile" href={href} target="_blank" rel="noopener" aria-describedby={id} title={line}>
          {inside}
        </a>
      )}
      <span id={id} hidden>
        {line}
      </span>
    </li>
  );
}

export const Tiles = ({ of, then, children }: { of: Control[]; then?(): void; children?: React.ReactNode }) => (
  <ul className="op-tiles">
    {of.map((c) => (
      <Tile key={c.name} {...c} then={then} />
    ))}
    {children}
  </ul>
);

const MORE = { icon: MoreSign, name: "More", line: "What few need, and what is good to know." };
/** Opens the menu with the rest. */
export const More = ({ onClick }: { onClick(): void }) => <Tile {...MORE} aria-haspopup="dialog" onClick={onClick} />;

/** The one large button, and in a few words what closing the page does instead. */
export function Stop({ sign: Sign, says, brief, className, onClick }: { sign: Icon; says: string; brief?: boolean; className?: string; onClick(): void }) {
  const voice = useVoice();
  const id = React.useId();
  return (
    <>
      <button type="button" className={`op-stop ${className ?? ""}`} aria-label={voice.end} aria-describedby={id} title={says} onClick={onClick}>
        <Sign />
        {brief ? voice.brief : voice.end}
      </button>
      <span id={id} hidden>
        {says}
      </span>
    </>
  );
}

/** So wide one is in the bar, in rem: at least a finger, and else its word. */
const FINGER = 2.75;
const widthOf = (name: string) => Math.max(FINGER, name.length * 0.35 + 0.25);
/** What stands beside them: the edges and "More", and in the same row the name of the phone and the button that pauses. */
const EDGES = 1 + FINGER;
const BESIDE = 6.5 + 7;

/** How many of them, from the first one on, the bar has room for. */
export function inBar(names: string[], rems: number): number {
  let left = rems - EDGES - (oneRow(rems) ? BESIDE : 0);
  const n = names.findIndex((name) => (left -= widthOf(name)) < 0);
  return n < 0 ? names.length : n;
}

/** The bar for the window as it is: with how many of them, and how high, in rem. */
export function useBar(names: string[]) {
  const [rems, setRems] = React.useState(() => window.innerWidth / remOf());
  React.useLayoutEffect(() => {
    const look = () => setRems(window.innerWidth / remOf());
    look();
    window.addEventListener("resize", look);
    return () => window.removeEventListener("resize", look);
  }, []);
  return { n: inBar(names, rems), two: !oneRow(rems), high: barOf(rems) };
}

/** For all that has its place by the bar. */
export const barHigh = (high: number) => ({ "--op-bar": `${high}rem` }) as React.CSSProperties;

interface BarProps {
  name: string;
  under?: React.ReactNode;
  first: Control[];
  /** The usual things have a row of their own. */
  two: boolean;
  high: number;
  onMore(): void;
  children: React.ReactNode;
}

/** Above a phone in its body: whose it is, the usual things, and the one that pauses. Always there, so nothing has to be opened for them. */
export const Bar = ({ name, under, first, two, high, onMore, children }: BarProps) => (
  <div className={two ? "op-bar two" : "op-bar"} style={barHigh(high)} tabIndex={-1} data-out="">
    <div className="op-name">
      <h1 title={name}>{name}</h1>
      {under}
    </div>
    <Tiles of={first}>
      <More onClick={onMore} />
    </Tiles>
    {children}
  </div>
);

interface MenuProps {
  /** What it is called: on a mobile like the phone. */
  title: string;
  /** What the phone costs. */
  cost?: React.ReactNode;
  first: Control[];
  seldom: Control[];
  /** From below, with the seldom ones behind a tile of their own. Else it is a panel, below the bar of this height (rem), or at the side. */
  at: "below" | "side" | number;
  state?: DemoState;
  route: Route;
  android: boolean;
  whole: boolean;
  /** The one large button, where it stands nowhere else. */
  children?: React.ReactNode;
}

/** A sheet from below on a mobile, a small panel on a computer. */
export const Menu = React.forwardRef<HTMLDialogElement, MenuProps>(function Menu({ title, cost, first, seldom, at, state, route, android, whole, children }, ref) {
  const own = React.useRef<HTMLDialogElement>(null);
  React.useImperativeHandle(ref, () => own.current!, []);
  const [more, setMore] = React.useState(false);
  const id = React.useId();
  const voice = useVoice();
  const touch = isPhone();
  const folded = at === "below";
  // The sheet goes first: what is chosen may put the focus somewhere.
  const close = () => own.current!.close();
  return (
    <dialog
      ref={own}
      aria-labelledby={id}
      className={folded ? "op-menu low" : at === "side" ? "op-menu side" : "op-menu"}
      style={typeof at === "number" ? barHigh(at) : undefined}
      onClick={(e) => e.target === e.currentTarget && close()}
      onClose={() => setMore(false)}
    >
      <div className="op-head">
        <h2 id={id}>{title}</h2>
        <button type="button" className="op-close" aria-label="Close the menu" onClick={close}>
          <CrossSign />
        </button>
      </div>
      {cost}
      {folded ? (
        <>
          <Tiles of={first} then={close}>
            <Tile {...MORE} aria-expanded={more} aria-controls={`${id}-more`} on={undefined} onClick={() => setMore(!more)} />
          </Tiles>
          <div id={`${id}-more`} hidden={!more} className="op-seldom">
            <Tiles of={seldom} then={close} />
          </div>
        </>
      ) : (
        <Tiles of={[...first, ...seldom]} then={close} />
      )}
      {children}
      <details className="op-know">
        <summary>Good to know</summary>
        <div>
          <p>{voice.untilWhen(state, isOwnWindow() ? "window" : "page")}</p>
          {touch ? null : (
            <p>
              Click to tap. Hold and drag to swipe. What you type goes to the phone, and the Tab key leaves it.{voice.leaves ? " Escape twice brings you back to the page, too." : ""}
            </p>
          )}
          {android ? <p>{NOT_IN_THE_ANDROID_PHONE}</p> : null}
          {android && whole ? <p>{FORGOTTEN_LOCK}</p> : null}
          <p>
            <span>Connection: </span>
            {route === "direct" ? "direct" : "through iogrid"}
          </p>
        </div>
      </details>
    </dialog>
  );
});
