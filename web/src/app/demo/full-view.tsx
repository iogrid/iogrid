"use client";

import * as React from "react";
import { Smartphone, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { FocusedHeading } from "@/components/visitor-message";
import { EndSign } from "@/design/icons";
import { isPhone } from "@/lib/demo/calls";
import { fromHomeScreen } from "@/lib/demo/full-screen";
import { isOwnWindow } from "@/lib/demo/own-window";
import { useVoice } from "@/lib/demo/voice";
import { THE_APP } from "@/lib/demo/words";
import { cn } from "@/lib/utils";

import { HeldIn } from "./body";
import { Bar, barHigh, controlsOf, Menu, Stop, useBar } from "./controls";
import { Dot } from "./dot";
import { AppLink } from "./link";
import { End, EndIt, EndsSoon, Notice, NOTICE, Stays, TypeField, Waiting, Warning, type WaitingProps } from "./parts";
import { useView, type ViewProps } from "./use-view";

/**
 * The whole screen, and nothing of a website (globals.css, visitor-page.tsx). Without `of` it only
 * lies on top of the website, for a browser that may still turn out to show that.
 */
export function Stage({ of, held, children }: { of?: "app" | "wait"; held?: boolean; children: React.ReactNode }) {
  return (
    // Clipped, not hidden: a browser scrolls a "hidden" box to a field that gets the focus.
    <div
      data-full={of}
      className={cn(
        "fixed inset-x-0 top-0 z-50 h-dvh overflow-clip [container-type:size] [-webkit-tap-highlight-color:transparent]",
        of === "app" ? cn("select-none [-webkit-touch-callout:none]", held ? "bg-night" : "bg-black") : "bg-background",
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

/** The app on the whole screen of a phone, as if it ran there. On a computer it is in the body of one, with a bar above it. */
export function FullView(props: ViewProps) {
  const { app, title, state, route, picture, notThere, stopped, locked, away, lost, cut, warning, keys, tell, toApp, onEnd: ask } = props;
  const view = useView(props);
  const { menu, link, held, typing, setTyping, spot, setSpot, android, whole, pages, shape, stays, asked, type, chosen } = view;
  const { untilWhen } = useVoice();
  const { first, seldom } = controlsOf(props, view, { dot: !held });
  const { n, two, high } = useBar(first.map((c) => c.name));
  const until = untilWhen(state, isOwnWindow() ? "window" : "page");
  const more = () => menu.current!.showModal();

  return (
    <Stage of={picture ? "app" : "wait"} held={!!held}>
      {/* It has its place before it is seen: the colour beside the picture comes from the first one, and a still app sends no second. */}
      <div className={cn("absolute inset-0", held && "op-below", !picture && "invisible")} style={held && barHigh(high)}>
        <div className={held ? "hold" : "contents"}>
          <HeldIn value={held}>{props.children}</HeldIn>
        </div>
      </div>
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
          {held ? (
            <Bar name={app} first={first.slice(0, n)} two={two} high={high} onMore={more}>
              <Stop sign={EndSign} says={until} brief onClick={ask} />
            </Bar>
          ) : (
            <Dot shape={shape} spot={spot} onSpot={setSpot} onOpen={more} />
          )}
        </>
      )}
      <div
        className="pointer-events-none absolute inset-x-0 top-0 mx-auto max-w-md select-text px-3 pt-[env(safe-area-inset-top)] text-foreground [&>*]:pointer-events-auto [&>*]:shadow-lg"
        style={held && picture ? { top: `${high}rem` } : undefined}
      >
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
        {picture && <Stays now={stays && !lost && !notThere} className={NOTICE} />}
      </div>
      <Menu
        ref={menu}
        title={held ? "More" : app}
        first={held ? first.slice(n) : first}
        seldom={seldom}
        at={held ? high : "below"}
        state={state}
        route={route}
        android={android}
        whole={whole}
      >
        {held ? null : (
          <Stop
            sign={EndSign}
            says={until}
            className="large"
            onClick={() => {
              menu.current!.close();
              ask();
            }}
          />
        )}
      </Menu>
    </Stage>
  );
}
