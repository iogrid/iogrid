"use client";

import * as React from "react";

import { HeldIn } from "@/app/demo/body";
import { Bar, barHigh, controlsOf, Menu, More, Stop, Tiles, useBar } from "@/app/demo/controls";
import { Dot } from "@/app/demo/dot";
import { AppLink } from "@/app/demo/link";
import { Countdown, Stays, TypeField, useSoon, Warning, type Warned } from "@/app/demo/parts";
import type { Look } from "@/app/demo/player";
import { useView, type ViewProps } from "@/app/demo/use-view";
import { Button, LogoSign, short, Still } from "@/design";
import { CrossSign, PauseSign } from "@/design/icons";
import { bodyOf } from "@/lib/demo/body";
import { isPhone } from "@/lib/demo/calls";
import { fromHomeScreen } from "@/lib/demo/full-screen";
import { isOwnWindow } from "@/lib/demo/own-window";
import { secondsLeft, STEPS, usualSeconds } from "@/lib/demo/progress";
import { useVoice } from "@/lib/demo/voice";
import { clock, TELLS_YOU, whichCan } from "@/lib/demo/words";
import { aheadOf, billingOf, forGood, inLine, inMinutes, ITS_MAC, type Phone } from "@/lib/phones";
import { anotherSize } from "@/lib/phone-size";
import { platformOf } from "@/lib/platform";
import { useSettled } from "@/lib/use-settled";
import { cn } from "@/lib/utils";

import { aboutIt, AllPhones, Told, useMine, Way, Whole } from "./frame";
import { Rise } from "./rise";
import { TellMe } from "./tell-me";
import { useCost, type Cost } from "./use-cost";

/** After so many seconds without a Mac it is a line, and no moment any more. */
const A_LINE = 10;

/** Whoever pays for it reads that it does not yet. */
const FREE_YET = "It costs nothing until it is open.";

/** An open phone on the page of its owner: first how it opens, then the phone, and beside it what it costs and what one can do. */
function OwnView(props: ViewProps) {
  const { state, picture, notThere, stopped, locked, away, lost, cut, warning, keys, tell, toApp, onEnd } = props;
  const view = useView(props);
  const { menu, link, layout, held, typing, setTyping, spot, setSpot, android, whole, pages, shape, stays, asked, type, chosen } = view;
  const { workspace, id, phone } = useMine();
  const voice = useVoice();
  const { cost, again } = useCost(workspace, id);
  const soon = useSoon(picture && asked === undefined ? warning : undefined);
  const name = voice.name ?? props.app;
  const touch = isPhone();
  const cols = layout === "cols";
  const bar = layout === "bar";
  const { first, seldom } = controlsOf(props, view, { dot: layout === "only", add: whole && phone?.stays ? aboutIt({ workspace, id }, true) : undefined });
  const { n, two, high } = useBar(first.map((c) => c.name));
  const other = anotherSize(phone?.opening?.size ?? phone?.size, props.hello);
  const [read, setRead] = React.useState(false);
  const until = voice.untilWhen(state, isOwnWindow() ? "window" : "page");

  const more = () => {
    again();
    menu.current!.showModal();
  };
  const low = soon.shown ? <Low soon={soon} phone={phone} buy={billingOf(workspace)} flat={!cols} onClose={cols ? undefined : () => {
    soon.close();
    // He may be typing into the text field: the keyboard of his phone stays.
    if (!(document.activeElement instanceof HTMLInputElement)) toApp();
  }} /> : null;

  return (
    <Whole of={picture ? "app" : "wait"}>
      {/* It has its place before it is seen: the colour beside the picture comes from the first one, and a still app sends no second. */}
      <div className={cn("ph1 field night on", bar ? "op-below" : layout, shape > 1 && "turned", layout === "only" && "!bg-black", !picture && "invisible")} style={bar ? barHigh(high) : held ? aspect(bodyOf(shape, android ? "android" : "ios")) : undefined}>
        {cols ? (
          <div className="s1">
            <Way />
            <h1>{name}</h1>
            <CostNow cost={cost} />
            {low}
          </div>
        ) : null}
        <div key="hold" className="hold">
          <HeldIn value={held}>{props.children}</HeldIn>
        </div>
        {/* After the picture, so that the Tab key leads from there to it. */}
        {bar && picture ? (
          <Bar name={name} under={<small>{cost?.free ? "On your own Mac" : cost?.used === undefined ? null : `${short(cost.used)} GRID so far`}</small>} first={first.slice(0, n)} two={two} high={high} onMore={more}>
            <Stop sign={PauseSign} says={until} brief onClick={onEnd} />
          </Bar>
        ) : null}
        {cols ? (
          <div className="ctl outline-none" tabIndex={-1} data-out="">
            <Stop sign={PauseSign} says={until} className="large" onClick={onEnd} />
            <Tiles of={first}>
              <More onClick={more} />
            </Tiles>
          </div>
        ) : null}
        {layout === "under" || layout === "beside" ? (
          <div className="thinw">
            <div className="thin outline-none" tabIndex={-1} data-out="">
              <Way className="gohome">
                <LogoSign />
                <span className="vh">io Grid</span>
              </Way>
              <span className="tx">
                <Line cost={cost} name={name} />
              </span>
              <ul className="op-tiles">
                <More onClick={more} />
              </ul>
              <Stop sign={PauseSign} says={until} brief onClick={onEnd} />
            </div>
          </div>
        ) : null}
      </div>
      {picture ? null : <Opens {...props} name={name} onStop={onEnd} />}
      {picture ? (
        <>
          {/* From the Home Screen his own clock and battery stand here. The phone has its own below. */}
          {fromHomeScreen() ? <div aria-hidden="true" className="pointer-events-none absolute inset-x-0 top-0 h-[env(safe-area-inset-top)] bg-black" /> : null}
          <p id={props.keysHelp} role="status" className="vh">
            {keys ? "You are tapping with keys. The arrow keys move the point. Enter taps, and holds for as long as you keep it pressed. Shift and an arrow key swipe. All other keys type into the app." : ""}
          </p>
          {layout === "only" ? <Dot shape={shape} spot={spot} onSpot={setSpot} onOpen={more} /> : null}
        </>
      ) : null}
      <div className="over1 select-text" style={bar ? { top: `${high}rem` } : undefined}>
        {typing && picture ? (
          <div className="note1 flex items-start gap-2">
            <div className="min-w-0 flex-1">
              <TypeField tell={tell} wanted={props.wanted} locked={locked} pastes={typing === "paste"} />
            </div>
            <button type="button" className="xx" aria-label="Close the text field" onClick={chosen(() => setTyping(undefined))}>
              <CrossSign />
            </button>
          </div>
        ) : null}
        {other && picture && !read ? (
          <div className="note1 flex items-start gap-2">
            <p role="status" className="min-w-0 flex-1">
              {other}
            </p>
            <button type="button" className="xx" aria-label="Close this message" onClick={chosen(() => setRead(true))}>
              <CrossSign />
            </button>
          </div>
        ) : null}
        {lost ? (
          <div className="note1">
            <p>{lost}</p>
            {cut ? (
              <Button small look="line" onClick={onEnd}>
                {voice.question.yes}
              </Button>
            ) : null}
          </div>
        ) : null}
        {!lost && notThere ? (
          <div className="note1">
            <p>{notThere}</p>
            {stopped && !whole ? (
              <Button small onClick={chosen(props.onRestart)}>
                Start the app again
              </Button>
            ) : null}
            {away ? (
              <Button small look="line" onClick={onEnd}>
                {voice.question.yes}
              </Button>
            ) : null}
          </div>
        ) : null}
        {props.letter && picture && !typing && !lost && !notThere ? (
          <div className="note1">
            <p>This letter does not reach the phone from here.</p>
            <Button small onClick={() => type("type")}>
              {touch ? "Use your own keyboard" : "Use a text field"}
            </Button>
          </div>
        ) : null}
        <AppLink ref={link} whole={whole} pages={pages} android={android} locked={locked} linked={props.linked} tell={tell} toApp={toApp} />
        {asked !== undefined ? <Warning key={asked} seconds={warning!.seconds} at={asked} onStay={chosen(() => tell({ t: "stay" }))} /> : null}
        {picture ? <Stays now={stays && !lost && !notThere} className="note1" /> : null}
        {/* It is there before it says something: only then a screen reader reads that out. And not each minute. */}
        <p role="status" className="vh">
          {soon.shown ? `${soon.last ? "Less than a minute left." : "Your phone closes soon."} ${after(soon, phone)}` : ""}
        </p>
        {cols ? null : low}
      </div>
      {/* What stands beside or above the phone already is not in it a second time. */}
      <Menu
        ref={menu}
        title={held ? "More" : name}
        cost={cols ? null : <Money cost={cost} buy={billingOf(workspace)} />}
        first={cols ? [] : bar ? first.slice(n) : first}
        seldom={seldom}
        at={bar ? high : cols ? "side" : "below"}
        state={state}
        route={props.route}
        android={android}
        whole={whole}
      >
        {held ? null : (
          <Stop
            sign={PauseSign}
            says={until}
            className="large"
            onClick={() => {
              menu.current!.close();
              onEnd();
            }}
          />
        )}
      </Menu>
    </Whole>
  );
}

/** So wide the phone is for its height. */
const aspect = ({ width, height }: { width: number; height: number }) => ({ "--aspect": width / height }) as React.CSSProperties;

/** One short line, and where he buys more: that opens beside the phone. */
function Money({ cost, buy }: { cost?: Cost; buy: string }) {
  if (!cost) return null;
  const { used, free, left, enough } = cost;
  return (
    <div className="op-money" data-testid="used">
      <p title={enough && `${left} GRID left, ${enough}`}>
        {used === undefined ? null : (
          <b>
            {short(used)} GRID so far{free ? ", on your own Mac" : ""}
          </b>
        )}
        {left === undefined ? null : <span> {left} left</span>}
      </p>
      {left === undefined || free ? null : (
        <a href={buy} target="_blank" rel="noopener">
          Buy GRID
        </a>
      )}
    </div>
  );
}

/** Large, at the left of the phone. */
function CostNow({ cost }: { cost?: Cost }) {
  if (!cost) return <div className="cbox" />;
  const { used, next, left, enough, free } = cost;
  return (
    <div className="cbox" data-testid="used">
      {used === undefined ? null : (
        <p className="cost">
          <span className="num">{short(used)}</span> <span className="ru">GRID so far</span>
        </p>
      )}
      {next ? <p className="soft">{next}</p> : null}
      {left === undefined ? null : (
        <p className="mt-3.5">
          <b>
            {left} GRID left{enough && !free ? "," : ""}
          </b>{" "}
          <span className="soft">{enough}</span>
        </p>
      )}
    </div>
  );
}

/** The same in two short lines. */
function Line({ cost, name }: { cost?: Cost; name: string }) {
  if (!cost || cost.used === undefined) return <b>{name}</b>;
  return (
    <>
      <b>{short(cost.used)} GRID so far</b>
      <small>{cost.free ? "On your own Mac" : cost.left === undefined ? name : `${cost.left} left`}</small>
    </>
  );
}

type Soon = ReturnType<typeof useSoon>;

/** What happens then. */
const after = ({ reason }: Pick<Soon, "reason">, phone?: Phone) => {
  if (reason === "moving") {
    if (phone?.stays === false) return `${ITS_MAC} Then this phone is gone, with what you did on it.`;
    return `${ITS_MAC} ${phone?.keeps_data ? "It is saved first, then it opens again on another Mac." : "Then you can open it again on another Mac, and it starts fresh."}`;
  }
  if (reason !== "no_credit") return "";
  if (phone?.stays === false) return "Then it is gone.";
  return phone?.keeps_data ? "Then it pauses, nothing is lost." : "Then it pauses.";
};

/** His GRID are nearly used up, or its Mac has to go. That is one calm line, and he has some minutes. */
function Low({ soon, phone, buy, flat, onClose }: { soon: Soon; phone?: Phone; buy: string; flat: boolean; onClose?(): void }) {
  const minutes = Math.ceil(soon.left / 60);
  return (
    <div className={cn("lowl", flat && "flat")}>
      <p>
        <b role="timer">{soon.reason === "moving" ? `${clock(soon.left)} left.` : minutes > 1 ? `${inMinutes(minutes)} left.` : "Less than a minute left."}</b> {after(soon, phone)}
      </p>
      {soon.reason === "no_credit" ? (
        // Beside the phone, so that it stays.
        <a className="btn lo" href={buy} target="_blank" rel="noopener">
          Buy GRID
        </a>
      ) : null}
      {onClose ? (
        <button type="button" className="xx" aria-label="Close this message" onMouseDown={(e) => e.preventDefault()} onClick={onClose}>
          <CrossSign />
        </button>
      ) : null}
    </div>
  );
}

/** Until the first picture: how far it is, or who is before him. */
function Opens({ state, progress, happens, held, late, away, name, onStop }: ViewProps & { name: string; onStop(): void }) {
  const voice = useVoice();
  const { workspace, id, phone, paid } = useMine();
  const kind = platformOf(state ?? {}) ?? phone?.platform;
  // The page looks each second, so this is as old as that.
  const waited = state?.state === "waiting" ? state.waited_seconds + (Date.now() - state.at) / 1000 : 0;
  const none = state?.state === "waiting" && state.none_can;
  const which = none ? whichCan(state) : undefined;
  if (state?.state === "waiting" && (none || aheadOf(state) || waited > A_LINE))
    return (
      <Told
        title={inLine(state)}
        tab={null} // the player says it
        text={
          none
            ? `${which ? `${which}, and none is here now. ` : ""}${name} opens by itself if one comes within 24 hours. You can close this page. ${FREE_YET}`
            : `${name} opens by itself. Keep this page open so long, it keeps your place. ${FREE_YET}`
        }
        after={
          none ? (
            <>
              <TellMe workspace={workspace} id={id} tells={state.tells} />
              <p className="small soft mt-4">
                If it opens while you are away, it {phone?.stays === false ? "is over" : "pauses"} after 15 minutes, and only these cost GRID.
              </p>
            </>
          ) : (
            <p className="small soft mt-4">
              You have been waiting for <Countdown from={state.waited_seconds} at={state.at} up />.{asleep(held)}
            </p>
          )
        }
      >
        <Button look="line" onClick={onStop}>
          Stop waiting
        </Button>
        <AllPhones />
      </Told>
    );
  const runs = state?.state === "running";
  const first = !progress || progress.step === "line";
  const seconds = away || late ? undefined : first ? kind && usualSeconds(kind) : secondsLeft(progress);
  const { machine, phone: starts, install, open } = voice.steps ?? {};
  const steps = [...(paid ? [`Your ${paid} GRID are here`] : []), machine, starts, install, open].map((s) => s ?? "");
  return (
    <Rise
      title={late ? `${name} takes longer than usual.` : seconds === undefined ? `${name} is opening.` : `until ${name} opens`}
      seconds={seconds}
      share={progress?.share}
      steps={steps}
      at={(paid ? 1 : 0) + Math.max(0, (progress ? STEPS.indexOf(progress.step) : 0) - 1)}
      warn={away ? happens : undefined}
      note={
        <>
          {late ? `${TELLS_YOU} ` : ""}
          {FREE_YET}
          {asleep(held)}
        </>
      }
      kind={kind}
      form={phone?.size}
      stop={runs ? voice.end : "Stop"}
      onStop={onStop}
    />
  );
}
/** Where the page cannot keep the screen of a mobile on. */
const asleep = (held: boolean) => (isPhone() && !held ? " Touch the page now and then, so that your screen stays on." : "");

/** Before something goes that is not kept. The safe answer is the full button. */
const OwnQuestion: Look["Question"] = React.forwardRef(function OwnQuestion({ onEnd, onGoOn, onClose, asked, ends = "phone" }, ref) {
  const own = React.useRef<HTMLDialogElement>(null);
  React.useImperativeHandle(ref, () => own.current!, []);
  const id = React.useId();
  const { question } = useVoice();
  const { phone } = useMine();
  const ready = useSettled(`${asked} ${ends}`); // the picture can come while he reads
  const gone = phone?.stays === false ? ` ${forGood(phone)}` : "";
  const words = {
    phone: { ...question, no: "Keep it open" },
    line: { title: "Stop waiting?", text: `You lose your place in the line.${gone}`, yes: "Stop waiting", no: "Keep waiting" },
    order: { title: "Stop waiting?", text: `Then it does not open by itself.${gone}`, yes: "Stop waiting", no: "Keep waiting" },
    start: { title: "Stop it?", text: `Then it does not open now.${gone}`, yes: "Stop", no: "Let it open" },
  }[ends];
  const then = (what?: () => void) => () => {
    own.current!.close();
    what?.();
  };
  return (
    <dialog ref={own} className="sheet" aria-labelledby={id} onClose={onClose}>
      <h2 id={id}>{words.title}</h2>
      <p>{words.text}</p>
      <Still ready={ready} className="row mt-6">
        <Button onClick={then(onGoOn)}>{words.no}</Button>
        <Button look="line" onClick={then(onEnd)}>
          {words.yes}
        </Button>
      </Still>
    </dialog>
  );
});

export const OWN: Look = { View: OwnView, Question: OwnQuestion };
export type { Warned };
