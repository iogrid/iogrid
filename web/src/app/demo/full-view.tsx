"use client";

import * as React from "react";
import { Smartphone, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { FocusedHeading } from "@/components/visitor-message";
import { isPhone } from "@/lib/demo/calls";
import { fromHomeScreen, goFull, mayBeFull } from "@/lib/demo/full-screen";
import { THE_APP } from "@/lib/demo/words";
import { cn } from "@/lib/utils";

import { Dot } from "./dot";
import { AppLink } from "./link";
import { Menu } from "./menu";
import { End, EndIt, EndsSoon, Notice, TypeField, Waiting, Warning, type WaitingProps } from "./parts";
import { useView, type ViewProps } from "./use-view";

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

/** The app on the whole screen of a phone, as if it ran there, or in all of its own window on a computer. */
export function FullView(props: ViewProps) {
  const { app, title, state, route, picture, notThere, stopped, locked, away, lost, cut, warning, two, keys, tell, toApp, onEnd: ask } = props;
  const { menu, link, typing, setTyping, spot, setSpot, full, android, whole, pages, buttons, push, shape, asked, turn, move, type, paste, chosen } = useView(props);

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
