"use client";

import * as React from "react";
import { flushSync } from "react-dom";
import { Smartphone, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { FocusedHeading } from "@/components/visitor-message";
import { holdBack } from "@/lib/demo/back";
import { isPhone } from "@/lib/demo/calls";
import { snaps, restsAt, type Spot } from "@/lib/demo/dot";
import { fromHomeScreen, goFull, hold, isApple, mayBeFull, useFull, useSideways } from "@/lib/demo/full-screen";
import { fit, isOwnWindow } from "@/lib/demo/own-window";
import { BUTTONS, textMessages, type DemoState, type Hello, type Linked, type PhoneButton, type ToServer } from "@/lib/demo/protocol";
import type { Route } from "@/lib/demo/ways";
import { THE_APP } from "@/lib/demo/words";
import { platformOf } from "@/lib/platform";
import { cn } from "@/lib/utils";

import { Dot } from "./dot";
import { AppLink } from "./link";
import { Menu } from "./menu";
import { End, EndIt, EndsSoon, Notice, TypeField, Waiting, Warning, type WaitingProps, type Warned } from "./parts";

/**
 * The whole screen, and nothing of a website (globals.css, visitor-page.tsx). Without `of` it only
 * lies on top of the website, for a browser that may still turn out to show that.
 */
export function Stage({ of, children }: { of?: "app" | "wait"; children: React.ReactNode }) {
  return (
    // Clipped, not hidden: a browser scrolls a "hidden" box to a field that gets the focus.
    <div
      data-full={of}
      className={cn(
        "fixed inset-x-0 top-0 z-50 h-dvh overflow-clip [container-type:size] [-webkit-tap-highlight-color:transparent]",
        of === "app" ? "select-none bg-black [-webkit-touch-callout:none]" : "bg-background",
      )}
    >
      {children}
    </div>
  );
}

/** The name in the middle. */
export const NAME = "mt-4 text-balance text-2xl font-bold tracking-tight";

/**
 * The screen until the app is there: its tile, its name, and what there is to do or to know. The
 * first two keep their place from the page before the start to the end of the wait, so that the one
 * goes over into the other.
 */
export function Cover({ app, title, children }: { app: string; title: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="absolute inset-0 overflow-y-auto overscroll-contain bg-background pb-[max(1.5rem,env(safe-area-inset-bottom))] pl-[max(1.5rem,env(safe-area-inset-left))] pr-[max(1.5rem,env(safe-area-inset-right))] pt-[max(1.5rem,env(safe-area-inset-top))]">
      <div className="mx-auto flex min-h-full w-full max-w-sm flex-col gap-6 portrait:pt-[max(0px,calc(50cqh-17rem))] landscape:max-w-3xl landscape:flex-row landscape:items-center landscape:gap-12">
        <div className="flex flex-col items-center text-center landscape:w-56 landscape:shrink-0">
          {/* Our service knows the name of the app, and not its picture. */}
          <span aria-hidden="true" className="flex h-20 w-20 items-center justify-center rounded-[1.375rem] bg-primary text-4xl font-bold text-primary-foreground shadow-lg">
            {app === THE_APP ? <Smartphone className="h-10 w-10" strokeWidth={1.75} /> : [...app][0]!.toUpperCase()}
          </span>
          {title}
        </div>
        <div className="flex min-w-0 flex-1 flex-col">{children}</div>
      </div>
    </div>
  );
}

/** The start of the demo: how far it is, and how long it still takes. */
export function FullWait({ app, title, onStop, ...waiting }: WaitingProps & { app: string; title: string; onStop?(): void }) {
  return (
    <Cover app={app} title={<FocusedHeading className={NAME}>{title}</FocusedHeading>}>
      <Waiting {...waiting} />
      {/* Not where "Open" was: a second tap on that must not stop what it has begun. */}
      {onStop && (
        <div className="mt-auto pt-6">
          <End text={waiting.state?.state === "running" ? undefined : "Stop waiting"} className="w-full" onEnd={onStop} />
        </div>
      )}
    </Cover>
  );
}

interface Props extends WaitingProps {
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

/** The app on the whole screen of a phone, as if it ran there, or in all of its own window on a computer. */
export function FullView(props: Props) {
  const { app, title, state, hello, route, picture, notThere, stopped, locked, away, lost, cut, warning, question, two, keys, tell, toApp } = props;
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
  const buttons = whole ? BUTTONS.filter((b) => hello.buttons!.includes(b)) : android ? (["back"] as const) : [];
  const push = (name: PhoneButton) => tell({ t: "button", name });
  const shape = hello ? hello.width / hello.height : 1;
  const ask = () => question.current!.showModal();

  // The button of his phone to go back, or a swipe from its edge, belongs to the app.
  const back = React.useRef(() => {});
  back.current = () => {
    if (menu.current!.open) menu.current!.close();
    else if (link.current!.open) link.current!.close();
    else if (question.current!.open) question.current!.close();
    else if (typing) setTyping(undefined);
    else if (!picture) ask();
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
    if (menu.current!.open) menu.current!.close();
    if (link.current!.open) link.current!.close();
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
      props.onLetter(false);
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

  return (
    <Stage of={picture ? "app" : "wait"}>
      {/* It has its place before it is seen: the colour beside the picture comes from the first one, and a still app sends no second. */}
      <div className={cn("absolute inset-0", !picture && "invisible")}>{props.children}</div>
      {!picture && (
        <FullWait app={app} title={title} state={state} progress={props.progress} happens={props.happens} held={props.held} late={props.late} away={away} onStop={ask} />
      )}
      {picture && (
        <>
          {/* From the Home Screen the visitor's own clock and battery stand here. The simulated phone has its own below. */}
          {fromHomeScreen() && <div aria-hidden="true" className="pointer-events-none absolute inset-x-0 top-0 h-[env(safe-area-inset-top)] bg-black" />}
          <p id={props.keysHelp} role="status" className="sr-only">
            {keys &&
              "You are tapping with keys. The arrow keys move the point. Enter taps, and holds for as long as you keep it pressed. Shift and an arrow key swipe. All other keys type into the app."}
          </p>
          <Dot shape={shape} spot={spot} onSpot={setSpot} onOpen={() => menu.current!.showModal()} />
        </>
      )}
      <div className="pointer-events-none absolute inset-x-0 top-0 mx-auto max-w-md select-text px-3 pt-[env(safe-area-inset-top)] text-foreground [&>*]:pointer-events-auto [&>*]:shadow-lg">
        {typing && picture && (
          <div className="mt-3 flex items-start gap-2 rounded-lg border border-border bg-background p-3">
            <div className="min-w-0 flex-1">
              <TypeField tell={tell} wanted={props.wanted} locked={locked} pastes={typing === "paste"} />
            </div>
            <Button variant="ghost" size="icon" aria-label="Close the text field" className="-mr-1 -mt-1 h-11 w-11 shrink-0" onClick={chosen(() => setTyping(undefined))}>
              <X aria-hidden="true" className="h-5 w-5" />
            </Button>
          </div>
        )}
        {lost && (
          <Notice>
            {lost}
            {cut && <EndIt onClick={ask} />}
          </Notice>
        )}
        {!lost && notThere && (
          <Notice>
            {notThere}
            {stopped && !whole && (
              <Button size="lg" className="mt-3 flex" onClick={chosen(props.onRestart)}>
                Start the app again
              </Button>
            )}
            {away && <EndIt onClick={ask} />}
          </Notice>
        )}
        {props.letter && picture && !typing && !lost && !notThere && (
          <Notice>
            This letter does not reach the phone from here.
            <Button size="lg" className="mt-3 flex" onClick={() => type("type")}>
              {isPhone() ? "Use your own keyboard" : "Use a text field"}
            </Button>
          </Notice>
        )}
        <AppLink ref={link} whole={whole} pages={pages} android={android} locked={locked} linked={props.linked} tell={tell} toApp={toApp} />
        {asked !== undefined && <Warning key={asked} seconds={warning!.seconds} at={asked} onStay={chosen(() => tell({ t: "stay" }))} />}
        {picture && <EndsSoon warned={asked === undefined ? warning : undefined} toApp={toApp} />}
      </div>
      <Menu
        ref={menu}
        app={app}
        state={state}
        route={route}
        android={android}
        locked={locked}
        two={two}
        keys={keys}
        onFull={isPhone() && mayBeFull() && !full ? chosen(() => void goFull()) : undefined}
        buttons={buttons}
        onButton={(name) => chosen(() => push(name))()}
        onTurn={chosen(turn)}
        onType={() => type("type")}
        onPaste={() => void paste()}
        // An app that ends shows the home screen, and is opened again there.
        onRestart={whole ? undefined : chosen(props.onRestart)}
        whole={whole}
        pages={pages}
        onLink={() => link.current!.showModal()}
        onMove={chosen(move)}
        onTwo={chosen(() => props.onTwo(!two))}
        onKeys={chosen(() => props.onKeys(!keys))}
        onEnd={ask}
      />
    </Stage>
  );
}
