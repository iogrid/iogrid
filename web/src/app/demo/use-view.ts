"use client";

import * as React from "react";
import { flushSync } from "react-dom";

import { holdBack } from "@/lib/demo/back";
import { isPhone } from "@/lib/demo/calls";
import { snaps, restsAt, type Spot } from "@/lib/demo/dot";
import { goFull, hold, isApple, useFull, useSideways } from "@/lib/demo/full-screen";
import { fit, isOwnWindow } from "@/lib/demo/own-window";
import { BUTTONS, textMessages, type DemoState, type Hello, type Linked, type PhoneButton, type ToServer } from "@/lib/demo/protocol";
import type { Route } from "@/lib/demo/ways";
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
  const shape = hello ? hello.width / hello.height : 1;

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

  // He turns his phone: the simulated one turns with it, or as soon as it can be reached again. Only the first time its own
  // shape counts: when he turns back at once, its word about the turn before is still on its way.
  const wide = React.useRef(false);
  wide.current = shape > 1;
  const turned = React.useRef<boolean>();
  React.useEffect(() => {
    if (!isPhone() || !picture || locked || turned.current === sideways) return;
    const first = turned.current === undefined;
    turned.current = sideways;
    if (!first || sideways !== wide.current) tell({ t: "rotate", to: sideways ? "landscape" : "portrait" });
  }, [picture, locked, sideways, tell]);

  // The window of its own has the shape of the phone, also when that is turned.
  const shown = React.useRef<number>();
  const said = hello !== undefined;
  React.useEffect(() => {
    if (!said || !isOwnWindow()) return;
    fit(shape, shown.current !== undefined && shown.current > 1 !== shape > 1);
    shown.current = shape;
  }, [said, shape]);

  // Behind an open menu nobody could see, press or hear it.
  const asked = warning?.reason === "idle" ? warning.at : undefined;
  React.useLayoutEffect(() => {
    if (asked === undefined) return;
    if (menu.current?.open) menu.current.close();
    if (link.current?.open) link.current.close();
    if (question.current?.open) question.current.close();
  }, [asked, question]);

  const turn = () => {
    const to = wide.current ? "portrait" : "landscape";
    tell({ t: "rotate", to });
    if (full) void hold(to);
  };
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
  return { menu, link, typing, setTyping, spot, setSpot, full, android, whole, pages, buttons, push, shape, asked, turn, move, type, paste, chosen };
}
