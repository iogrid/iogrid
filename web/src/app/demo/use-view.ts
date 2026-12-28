"use client";

import * as React from "react";
import { flushSync } from "react-dom";

import { holdBack } from "@/lib/demo/back";
import { frameOf } from "@/lib/demo/body";
import { isPhone } from "@/lib/demo/calls";
import { snaps, restsAt, type Spot } from "@/lib/demo/dot";
import { goFull, hold, isApple, isFull, useFull, useSideways } from "@/lib/demo/full-screen";
import { fit, isOwnWindow } from "@/lib/demo/own-window";
import { BUTTONS, textMessages, type DemoState, type Hello, type Linked, type PhoneButton, type ToServer } from "@/lib/demo/protocol";
import type { Route } from "@/lib/demo/ways";
import { useLayout } from "@/lib/phone-layout";
import { sizeOf } from "@/lib/phone-size";
import { platformOf } from "@/lib/platform";

import type { WaitingProps, Warned } from "./parts";

export interface ViewProps extends WaitingProps {
  app: string;
  title: string;
  state?: DemoState & { at: number };
  hello?: Hello;
  route: Route;
  picture: boolean;
  /** What is in the way of the app: opens, has stopped. */
  notThere?: string;
  stopped: boolean;
  /** The phone cannot be reached. */
  locked: boolean;
  /** Why there is no line, once it has lasted a while. */
  lost?: string;
  /** Nobody knows for how long there is none: he may want the end. */
  cut: boolean;
  warning?: Warned;
  question: React.RefObject<HTMLDialogElement>;
  /** He wants the end: he is asked first, where something is gone by it. */
  onEnd(): void;
  /** One step back before there is a picture. It is mostly a slip, so he is always asked. */
  onBack(): void;
  two: boolean;
  onTwo(on: boolean): void;
  keys: boolean;
  onKeys(on: boolean): void;
  keysHelp: string;
  /** The app waits for text. */
  wanted: boolean;
  /** He has typed a letter that only a text field can take. */
  letter: boolean;
  onLetter(lost: boolean): void;
  /** What became of the last link. */
  linked?: Linked;
  tell(m: ToServer): void;
  onRestart(): void;
  /** Gives the keys to the app. */
  toApp(): void;
  children: React.ReactNode;
}

/** A picture that does not come any more does not hold the page. */
const NOT_LONGER = 600;

/**
 * The shape for which the page and its window are made. The phone says that it is turned a moment before the first turned
 * picture is there. Until then all stays as it is, so that bar, body, window and picture turn in one step.
 */
function useShape(told: number, picture: boolean): number {
  const [shown, setShown] = React.useState<number>();
  const waits = picture && shown !== undefined && shown > 1 !== told > 1;
  React.useLayoutEffect(() => {
    const glass = document.querySelector("[data-glass]");
    const turned = () => glass?.hasAttribute("data-wide") === told > 1;
    if (!waits || !glass || turned()) return setShown(told);
    const watch = new MutationObserver(() => turned() && setShown(told));
    watch.observe(glass, { attributeFilter: ["data-wide"] });
    const late = setTimeout(() => setShown(told), NOT_LONGER);
    return () => {
      watch.disconnect();
      clearTimeout(late);
    };
  }, [waits, told]);
  return waits ? shown : told;
}

/** So long an app has for its answer to a turn, and so long one reads that there was none. */
const TURNS_WITHIN = 2_500;
const READS = 5_000;

/**
 * He has turned the phone, and what is open on it stays as it is: its home screen does, and some apps do. The phone itself
 * has kept the turn, and the next app would open lying on its side. So a turn that nobody saw is taken back, once he has
 * read of it: until then a slow one can still come.
 */
function useStays(told: number, lay: (sideways: boolean) => void) {
  const [stays, setStays] = React.useState(false);
  const timer = React.useRef<ReturnType<typeof setTimeout>>();
  /** Whether the phone lies on its side. It begins upright, and an app can show itself otherwise: a game that is always wide. */
  const lies = React.useRef(false);
  /** The turn that he has asked for, until it is seen or taken back. */
  const asks = React.useRef<boolean>();
  React.useEffect(() => {
    setStays(false);
    if (asks.current === told > 1) lies.current = asks.current;
    asks.current = undefined;
    return () => clearTimeout(timer.current);
  }, [told]);
  const turn = (sideways: boolean) => {
    clearTimeout(timer.current);
    setStays(false);
    asks.current = sideways;
    lay(sideways);
    timer.current = setTimeout(() => {
      setStays(true);
      timer.current = setTimeout(() => {
        setStays(false);
        const back = asks.current !== lies.current;
        asks.current = undefined;
        if (back) lay(lies.current);
      }, READS);
    }, TURNS_WITHIN);
  };
  return { stays, turn, lies, asks };
}

/** The shape of a phone until it has said its own. */
const USUAL = 0.46;

/** All that one can do with an open phone beside touching it, for whatever stands around the picture. */
export function useView({ hello, picture, locked, warning, question, onBack, onLetter, tell, toApp }: ViewProps) {
  const menu = React.useRef<HTMLDialogElement>(null);
  const link = React.useRef<HTMLDialogElement>(null);
  /** The text field is open, to type or to paste. */
  const [typing, setTyping] = React.useState<"type" | "paste">();
  const [spot, setSpot] = React.useState<Spot>();
  const full = useFull();
  const sideways = useSideways();
  const android = hello !== undefined && platformOf(hello) === "android";
  /** The phone of its owner. A visitor has one app, which fills it, and an Android phone its way back in that. */
  const whole = hello?.buttons !== undefined;
  const pages = whole && hello.browser === true;
  const buttons: readonly PhoneButton[] = whole ? BUTTONS.filter((b) => hello.buttons!.includes(b)) : android ? ["back"] : [];
  const push = (name: PhoneButton) => tell({ t: "button", name });
  const told = hello ? hello.width / hello.height : USUAL;
  const shape = useShape(told, picture);
  const { stays, turn: turns, lies, asks } = useStays(told, (sideways) => {
    const to = sideways ? "landscape" : "portrait";
    tell({ t: "rotate", to });
    if (isFull()) void hold(to);
  });
  const kind = android ? "android" : "ios";
  /** What stands around the picture, and whether that is the body of a phone. */
  const { layout, held } = useLayout(shape, kind);

  // The button of his phone to go back, or a swipe from its edge, belongs to the app.
  const back = React.useRef(() => {});
  back.current = () => {
    if (menu.current?.open) menu.current.close();
    else if (link.current?.open) link.current.close();
    else if (question.current?.open) question.current.close();
    else if (typing) setTyping(undefined);
    else if (!picture) onBack();
    else if (buttons.some((b) => b === "back")) push("back");
    else menu.current!.showModal();
  };
  React.useEffect(() => (isPhone() ? holdBack(() => back.current()) : undefined), []);

  // "Open" has asked for the full screen already. After the page was loaded again only a touch may ask. Once: he may
  // not want it. Never a touch on a control: what that opens would lie under the full screen, which comes after it.
  React.useEffect(() => {
    if (isApple() || !isPhone()) return;
    const touched = (e: TouchEvent) => {
      if (e.target instanceof Element && e.target.closest("button, a, input, textarea, summary, dialog")) return;
      window.removeEventListener("touchend", touched);
      void goFull();
    };
    window.addEventListener("touchend", touched);
    return () => window.removeEventListener("touchend", touched);
  }, []);

  // The full screen lies over all that was open before it, which could then be touched and not seen: that comes on top again.
  React.useLayoutEffect(() => {
    if (!full) return;
    for (const dialog of [menu.current, link.current, question.current]) {
      if (!dialog?.open) continue; // the first time the question is not even there
      dialog.close();
      dialog.showModal();
    }
  }, [full, question]);

  // He turns his phone: the simulated one turns with it, or as soon as it can be reached again. Not one in a body of its own:
  // that lies on a tablet as on a table. Only the first time its own shape counts: when he turns back at once, its word about the turn before is still on its way.
  const wide = React.useRef(false);
  wide.current = told > 1;
  const turned = React.useRef<boolean>();
  React.useEffect(() => {
    if (held || !isPhone() || !picture || locked || turned.current === sideways) return;
    const first = turned.current === undefined;
    turned.current = sideways;
    // On the whole screen "Turn" holds his own phone like the simulated one, which knows of it already.
    if (isFull() && asks.current === sideways) return;
    lies.current = sideways;
    if (!first || sideways !== wide.current) tell({ t: "rotate", to: sideways ? "landscape" : "portrait" });
  }, [held, picture, locked, sideways, tell, lies, asks]);

  // The window of its own has the shape of the phone, also when that is turned. On the whole screen it is no window: it gets its
  // shape after that. And a size that he has given it himself stays until the phone has another shape.
  const fitted = React.useRef<number>();
  const said = hello !== undefined;
  React.useEffect(() => {
    const { current: before } = fitted;
    if (!said || full || before === shape || !isOwnWindow()) return;
    fit(shape, kind, before !== undefined && before > 1 !== shape > 1);
    fitted.current = shape;
  }, [said, shape, kind, full]);

  // Behind an open menu nobody could see, press or hear it.
  const asked = warning?.reason === "idle" ? warning.at : undefined;
  React.useLayoutEffect(() => {
    if (asked === undefined) return;
    if (menu.current?.open) menu.current.close();
    if (link.current?.open) link.current.close();
    if (question.current?.open) question.current.close();
  }, [asked, question]);

  const turn = () => turns(!wide.current);
  const move = () => {
    const room = { width: window.innerWidth, height: window.innerHeight };
    const { x, y } = spot ?? restsAt(room, shape);
    setSpot(snaps({ x: x < room.width / 2 ? room.width : 0, y: Math.min(y, room.height * 0.6) }, room));
  };
  // At once, in the click: only then a phone shows its keyboard for the field.
  const type = (how: "type" | "paste") =>
    flushSync(() => {
      setTyping(how);
      onLetter(false);
    });
  // The simulated phone's own "Paste" knows only what was copied in it. A browser that does not let us read what he has copied, or asks
  // him and hears no, lets him paste it into the field himself.
  const paste = async () => {
    const copied = await navigator.clipboard?.readText?.().catch(() => "");
    if (!copied) return type("paste");
    textMessages(copied).forEach(tell);
    toApp();
  };
  const chosen = (what: () => void) => () => {
    what();
    toApp();
  };
  return { menu, link, layout, held: held ? frameOf(shape, kind, hello && sizeOf(hello)) : undefined, typing, setTyping, spot, setSpot, full, android, whole, pages, buttons, push, shape, stays, asked, turn, move, type, paste, chosen };
}
