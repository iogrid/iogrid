"use client";

import * as React from "react";

import { Dot } from "@/app/demo/dot";
import { AppLink } from "@/app/demo/link";
import { Countdown, TypeField, useSoon, Warning, type Warned } from "@/app/demo/parts";
import type { Look } from "@/app/demo/player";
import { useView, type ViewProps } from "@/app/demo/use-view";
import { Button, Logo, short, Still } from "@/design";
import { isPhone } from "@/lib/demo/calls";
import { fromHomeScreen, goFull, mayBeFull } from "@/lib/demo/full-screen";
import { secondsLeft, STEPS, usualSeconds } from "@/lib/demo/progress";
import { useVoice } from "@/lib/demo/voice";
import { TELLS_YOU } from "@/lib/demo/words";
import { useLayout } from "@/lib/phone-layout";
import { aheadOf, billingOf, forGood, inLine, inMinutes, type Phone } from "@/lib/phones";
import { platformOf } from "@/lib/platform";
import { useSettled } from "@/lib/use-settled";
import { cn } from "@/lib/utils";

import { AllPhones, Told, useMine, Way, Whole } from "./frame";
import { BringAnApp, BUTTON, Cross, Entry, Money, OwnMenu } from "./own-menu";
import { Rise } from "./rise";
import { useCost, type Cost } from "./use-cost";

/** The shape of a phone until it has said its own. */
const USUAL = 0.46;
/** After so many seconds without a Mac it is a line, and no moment any more. */
const A_LINE = 10;

/** Whoever pays for it reads that it does not yet. */
const FREE_YET = "It costs nothing until it is open.";

/** An open phone on the page of its owner: first how it opens, then the phone, and beside it what it costs and what one can do. */
function OwnView(props: ViewProps) {
  const { state, picture, notThere, stopped, locked, away, lost, cut, warning, two, keys, tell, toApp, onEnd } = props;
  const { menu, link, typing, setTyping, spot, setSpot, full, android, whole, pages, buttons, push, shape, asked, turn, move, type, paste, chosen } = useView(props);
  const { workspace, id, phone } = useMine();
  const voice = useVoice();
  const { cost, again } = useCost(workspace, id);
  const glass = props.hello ? shape : USUAL;
  const layout = useLayout(glass);
  const soon = useSoon(picture && asked === undefined ? warning : undefined);
  const name = voice.name ?? props.app;
  const touch = isPhone();
  const cols = layout === "cols";

  const more = () => {
    again();
    menu.current!.showModal();
  };
  const low = soon.shown ? <Low soon={soon} phone={phone} buy={billingOf(workspace)} flat={!cols} onClose={cols ? undefined : () => {
    soon.close();
    // He may be typing into the text field: the keyboard of his phone stays.
    if (!(document.activeElement instanceof HTMLInputElement)) toApp();
  }} /> : null;
  const pause = (small: boolean) => (
    <Button small={small} onClick={onEnd}>
      {voice.end}
    </Button>
  );

  return (
    <Whole of={picture ? "app" : "wait"}>
      {/* It has its place before it is seen: the colour beside the picture comes from the first one, and a still app sends no second. */}
      <div className={cn("ph1 field night on", layout, glass > 1 && "turned", layout === "only" && "only !bg-black", !picture && "invisible")} style={{ "--glass": glass } as React.CSSProperties}>
        {cols ? (
          <div className="s1">
            <Way />
            <h1>{name}</h1>
            <CostNow cost={cost} />
            {low}
          </div>
        ) : null}
        <div key="hold" className="hold">
          {props.children}
        </div>
        {cols ? (
          <div className="ctl outline-none" tabIndex={-1} data-out="">
            {pause(false)}
            <p className="soft small">{voice.untilWhen(state, "page")}</p>
            <ul className="quiet">
              {buttons.map((b) => (
                <Entry key={b} name={BUTTON[b].name} off={locked} onClick={chosen(() => push(b))} />
              ))}
              {whole && phone?.stays ? (
                <BringAnApp />
              ) : null}
              <Entry name="Turn it" off={locked} onClick={chosen(turn)} />
              <li>
                <button type="button" aria-haspopup="dialog" onClick={more}>
                  More
                </button>
              </li>
            </ul>
            {touch ? null : <p className="soft small">What you type goes to the phone. Escape twice brings you back here.</p>}
          </div>
        ) : null}
        {layout === "under" || layout === "beside" ? (
          <div className="thinw">
            <div className="thin">
              <Way className="gohome">
                <Logo />
                <span className="vh">io Grid</span>
              </Way>
              <span className="tx">
                <Line cost={cost} name={name} />
              </span>
              <button type="button" className="mr" data-out="" aria-haspopup="dialog" onClick={more}>
                More
              </button>
              {pause(true)}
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
      <div className="over1 select-text">
        {typing && picture ? (
          <div className="note1 flex items-start gap-2">
            <div className="min-w-0 flex-1">
              <TypeField tell={tell} wanted={props.wanted} locked={locked} pastes={typing === "paste"} />
            </div>
            <button type="button" className="xx" aria-label="Close the text field" onClick={chosen(() => setTyping(undefined))}>
              <Cross />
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
        {/* It is there before it says something: only then a screen reader reads that out. And not each minute. */}
        <p role="status" className="vh">
          {soon.shown ? `${soon.last ? "Less than a minute left." : "Your phone closes soon."} ${after(soon, phone)}` : ""}
        </p>
        {cols ? null : low}
      </div>
      <OwnMenu
        ref={menu}
        name={name}
        state={state}
        route={props.route}
        cost={cost}
        android={android}
        locked={locked}
        two={two}
        keys={keys}
        whole={whole}
        pages={pages}
        beside={cols}
        onFull={touch && mayBeFull() && !full ? chosen(() => void goFull()) : undefined}
        buttons={buttons}
        onButton={(b) => chosen(() => push(b))()}
        onTurn={chosen(turn)}
        onType={() => type("type")}
        onPaste={() => void paste()}
        // An app that ends shows the home screen, and is opened again there.
        onRestart={whole ? undefined : chosen(props.onRestart)}
        onLink={() => link.current!.showModal()}
        onMove={layout === "only" ? chosen(move) : undefined}
        onTwo={chosen(() => props.onTwo(!two))}
        onKeys={chosen(() => props.onKeys(!keys))}
        onEnd={onEnd}
      />
    </Whole>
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
  if (reason !== "no_credit") return "";
  if (phone?.stays === false) return "Then it is gone.";
  return phone?.keeps_data ? "Then it pauses, nothing is lost." : "Then it pauses.";
};

/** His GRID are nearly used up. That is one calm line, and he has some minutes. */
function Low({ soon, phone, buy, flat, onClose }: { soon: Soon; phone?: Phone; buy: string; flat: boolean; onClose?(): void }) {
  const minutes = Math.ceil(soon.left / 60);
  return (
    <div className={cn("lowl", flat && "flat")}>
      <p>
        <b role="timer">{minutes > 1 ? `${inMinutes(minutes)} left.` : "Less than a minute left."}</b> {after(soon, phone)}
      </p>
      {soon.reason === "no_credit" ? (
        // Beside the phone, so that it stays.
        <a className="btn lo" href={buy} target="_blank" rel="noopener">
          Buy GRID
        </a>
      ) : null}
      {onClose ? (
        <button type="button" className="xx" aria-label="Close this message" onMouseDown={(e) => e.preventDefault()} onClick={onClose}>
          <Cross />
        </button>
      ) : null}
    </div>
  );
}

/** Until the first picture: how far it is, or who is before him. */
function Opens({ state, progress, happens, held, late, away, name, onStop }: ViewProps & { name: string; onStop(): void }) {
  const voice = useVoice();
  const { phone, paid } = useMine();
  const kind = platformOf(state ?? {}) ?? phone?.platform;
  // The page looks each second, so this is as old as that.
  const waited = state?.state === "waiting" ? state.waited_seconds + (Date.now() - state.at) / 1000 : 0;
  if (state?.state === "waiting" && (aheadOf(state) || waited > A_LINE))
    return (
      <Told
        title={inLine(state)}
        tab={null} // the player says it
        text={`${name} opens by itself. Keep this page open so long, it keeps your place. ${FREE_YET}`}
        after={
          <p className="small soft mt-4">
            You have been waiting for <Countdown from={state.waited_seconds} at={state.at} up />.{asleep(held)}
          </p>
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
