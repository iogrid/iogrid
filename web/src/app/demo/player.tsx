"use client";

import * as React from "react";

import { demoState, keepAlso, recall, socketUrl } from "@/lib/demo/calls";
import { Connection } from "@/lib/demo/connection";
import { Edges } from "@/lib/demo/edges";
import type { Here } from "@/lib/demo/own-window";
import { goOn, isLate } from "@/lib/demo/progress";
import { isCut, type DemoState, type FromServer, type Hello, type Linked, type ToServer } from "@/lib/demo/protocol";
import { Screen } from "@/lib/demo/screen";
import { useVoice } from "@/lib/demo/voice";
import { Ways, type Route } from "@/lib/demo/ways";
import {
  NOT_THERE,
  TAKES_LONGER,
  THE_APP,
  isKept,
  waitingFor,
  type Words,
} from "@/lib/demo/words";
import { useTitle } from "@/lib/use-title";

import { FullView } from "./full-view";
import { Question, type Warned } from "./parts";
import { Phone } from "./phone";
import type { ViewProps } from "./use-view";

interface Props {
  buildUrl: string;
  id: string;
  viewerKey: string;
  /** What the start said. Not there after the page was loaded again. */
  first?: DemoState;
  /** The screen of his phone stays on. */
  held: boolean;
  /** Everything goes through the relay: he does not want the machine to see his address. */
  apart: boolean;
  /** The page that opened this window wants the end. */
  end: boolean;
  onOver(words: Words): void;
  onElsewhere(): void;
  /** He came back, and our service does not know his demo any more. */
  onGone(): void;
  onHere(h: Pick<Here, "says" | "stays" | "note" | "ending">): void;
  /** What stands around the picture. Without it the page of a visitor. */
  look?: Look;
}

/** The page around a phone, and the question before its end. */
export interface Look {
  View: React.ComponentType<ViewProps>;
  Question: typeof Question;
}

const VISITORS: Look = { View: FullView, Question };

/** After so many tries in a row the page asks without the socket. */
const ASK_AFTER = 4;

/** So long without a line is no more than a moment: nobody has to read about it. */
const A_MOMENT = 1_000;

/** So long after he came back a new connection says that he is here. */
const BACK_FOR = 30_000;

/** The demo from "Start" to its end: the line, the picture, and all that one can do. */
export function Player({ buildUrl, id, viewerKey, first, held, apart, end, onOver, onElsewhere, onGone, onHere, look = VISITORS }: Props) {
  const voice = useVoice();
  const canvas = React.useRef<HTMLCanvasElement>(null);
  const video = React.useRef<HTMLVideoElement>(null);
  const glass = React.useRef<HTMLCanvasElement>(null);
  const question = React.useRef<HTMLDialogElement>(null);
  const [asked, setAsked] = React.useState(false);
  const [state, setState] = React.useState(first && { ...first, at: Date.now() });
  const [hello, setHello] = React.useState<Hello>();
  const [device, setDevice] = React.useState<string>();
  const [progress, setProgress] = React.useState(() => goOn(recall().start, Date.now(), first));
  /** He wants the app started again, and the device has not answered yet: it may be at something else. */
  const [again, setAgain] = React.useState(false);
  const [keyboard, setKeyboard] = React.useState(false);
  /** He has typed a letter that only a text field can take. */
  const [letter, setLetter] = React.useState(false);
  const [linked, setLinked] = React.useState<Linked>();
  const [warning, setWarning] = React.useState<Warned>();
  const [picture, setPicture] = React.useState(false);
  const [route, setRoute] = React.useState<Route>("relay");
  const [open, setOpen] = React.useState(false);
  const [lost, setLost] = React.useState(0);
  /** There is no line, and for longer than a moment. */
  const [cut, setCut] = React.useState(false);
  const [blocked, setBlocked] = React.useState(false);
  const [two, setTwo] = React.useState(false);
  const [keys, setKeys] = React.useState(false);
  const keysHelp = React.useId();
  const [ending, setEnding] = React.useState(() => recall().ending === true);
  /** That takes longer than it should. */
  const [slow, setSlow] = React.useState(false);
  const send = React.useRef<(m: ToServer) => void>(() => {});
  const tell = React.useCallback((m: ToServer) => send.current(m), []);
  const ends = React.useRef({ onOver, onElsewhere, onGone, voice });
  ends.current = { onOver, onElsewhere, onGone, voice };
  /** Our service has told this page about the demo. */
  const known = React.useRef(first !== undefined);

  React.useEffect(() => {
    const over = (m: Pick<DemoState, "reason" | "idle_seconds">) => ends.current.onOver(ends.current.voice.ended(m));
    const unknown = () => (known.current ? ends.current.onOver(ends.current.voice.unknown) : ends.current.onGone());
    const edges = new Edges(glass.current!, glass.current!.parentElement!);
    const seen = () => {
      setPicture(true);
      ways.picture();
    };
    const screen = new Screen(canvas.current!, video.current!, tell, seen, edges);
    let opened = false;
    let gone = false;
    let back = 0;
    const message = (m: FromServer) => {
      switch (m.t) {
        case "demo":
          known.current = true;
          if (m.state === "ended") over(m);
          else setState({ ...m, at: Date.now() });
          return;
        case "hello":
          setHello(m);
          screen.begin(m);
          return;
        case "state":
          setAgain(false);
          return setDevice(m.state);
        case "keyboard":
          return setKeyboard(m.shown);
        case "link":
          return setLinked(m);
        case "line":
          return screen.paced(m.paces === true);
        case "warning":
          return setWarning(m.reason === "none" ? undefined : { ...m, at: Date.now() });
        default:
          return ways.message(m);
      }
    };
    const connection = new Connection(socketUrl(buildUrl, id), viewerKey, {
      message,
      picture: (p) => screen.picture(p),
      anew() {
        setOpen(false);
        ways.anew();
      },
      link(link, tries) {
        opened ||= link === "open";
        setOpen(link === "open");
        setLost(tries);
        if (tries > 0) setWarning(undefined); // the next connection says it again if it is still so
        if (link === "open") {
          setBlocked(false);
          if (Date.now() - back < BACK_FOR) tell({ t: "stay" });
        }
        if (tries === 0 || tries % ASK_AFTER !== 0) return;
        void demoState(buildUrl, id, viewerKey).then((a) => {
          if (gone) return;
          if (a.ok && a.value.state === "ended") over(a.value);
          else if (a.ok) setBlocked(!opened); // the service is there, and only the socket is not
          else if (a.refused === "not_found") unknown();
        });
      },
      closed(why) {
        if (why === "elsewhere") return ends.current.onElsewhere();
        if (why === "unknown") return unknown();
        // The state came before, unless it was lost on the way.
        void demoState(buildUrl, id, viewerKey).then((a) => {
          if (!gone) over(a.ok ? a.value : { reason: "interrupted" });
        });
      },
    });
    const goes = (to: Route) => {
      screen.use(to);
      setRoute(to);
    };
    const ways = new Ways(video.current!, (m) => connection.send(m), goes, !apart, connection.doubt);
    send.current = (m) => ways.send(m);
    connection.start();
    // Whoever looks at the page again is there, before he has touched the app.
    const isBack = () => {
      if (document.visibilityState !== "visible") return;
      back = Date.now();
      tell({ t: "stay" });
    };
    document.addEventListener("visibilitychange", isBack);
    return () => {
      gone = true;
      document.removeEventListener("visibilitychange", isBack);
      ways.close();
      connection.stop();
      screen.close();
      edges.close();
    };
  }, [buildUrl, id, viewerKey, apart, tell]);

  React.useEffect(() => {
    if (picture) return;
    const look = () => setProgress((was) => goOn(was, Date.now(), state, device));
    look();
    const t = setInterval(look, 1000);
    return () => clearInterval(t);
  }, [picture, state, device]);
  React.useEffect(() => {
    if (progress && progress.step !== recall().start?.step) keepAlso({ start: progress });
  }, [progress]);

  React.useEffect(() => {
    if (end) setEnding(true);
  }, [end]);
  // Nothing but this ends the phone, and until then its maker pays. So each new connection says it again: the service may have
  // another pod by then, which knows nothing of it.
  React.useEffect(() => {
    if (!ending) return;
    keepAlso({ ending: true });
    if (open) tell({ t: "end" });
  }, [ending, open, tell]);
  React.useEffect(() => {
    setSlow(false);
    if (!ending) return;
    const t = setTimeout(() => setSlow(true), 3000);
    return () => clearTimeout(t);
  }, [ending, open]);

  React.useEffect(() => {
    if (open) return setCut(false);
    const t = setTimeout(() => setCut(true), A_MOMENT);
    return () => clearTimeout(t);
  }, [open]);

  // The visitor may be in another tab while the machine starts.
  const app = voice.name ?? (state?.app || THE_APP); // a phone without an app says ""
  const idle = warning?.reason === "idle";
  const waits = state?.state === "waiting";
  /** The picture stands still, for want of a line to this page. Before the first one the page tells about the start, which goes on without it. */
  const still = picture && cut;
  /** The machine has no line, and that takes long. */
  const away = device === "away";
  const words = ending
    ? voice.ending.title
    : still
      ? "No connection"
      : idle
        ? "Are you still there?"
        : away
          ? "The phone has no connection"
          : picture
            ? `${app} is ready`
            : waits
              ? voice.waits
              : voice.starts;
  useTitle(words);
  const stays = state && state.away_seconds === undefined;
  const note = !ending ? undefined : !slow ? voice.ending.now : open ? voice.ending.noMac : voice.ending.noService;
  React.useEffect(() => onHere({ says: words, stays, note, ending: ending || undefined }), [words, stays, note, ending, onHere]);
  const toApp = React.useCallback(() => canvas.current?.focus({ preventScroll: true }), []);
  // The keyboard goes to the picture, unless it is in use somewhere else.
  const toPicture = React.useCallback(() => {
    const now = document.activeElement;
    if (!now || now === document.body || now.tagName === "H1") toApp();
  }, [toApp]);
  React.useEffect(() => {
    if (picture) toPicture();
  }, [picture, toPicture]);
  React.useEffect(() => {
    if (keys) canvas.current?.focus();
  }, [keys]);

  const its = device === "installing" ? voice.installs : device === "launching" ? voice.opens : undefined;
  const happens = !state ? voice.looks : away ? voice.away : (its ?? (voice.waitsFor ?? waitingFor)(state, device));
  // Only the start can take longer. A page that is loaded again begins with a step that is long over.
  const late = !away && state?.state === "starting" && progress !== undefined && isLate(progress);
  const now = again ? "launching" : device;
  const locked = isCut(now) || (picture && !open);
  const notThere = !picture ? undefined : now === "away" ? voice.away : now === "launching" && hello?.buttons ? voice.opens : NOT_THERE[now ?? ""];

  const runs = picture || state?.state === "running"; // the page may have been loaded again
  const title = runs ? app : waits ? `Waiting to start ${app}` : `${app} is starting`;
  const offline = still
    ? voice.cut
    : picture || lost < 2
      ? undefined
      : blocked
        ? "Your network does not let this page keep a connection open. Another network may help."
        : `The connection was lost. We are trying again.${state ? isKept(state) : ""}`;
  const restart = () => {
    tell({ t: "restart" });
    setAgain(true); // until the next state, which a new line begins with too
  };
  /** Who loses nothing by it is not asked. */
  const ask = () => {
    if (voice.asks === "open" ? runs : voice.asks) askHim();
    else setEnding(true);
  };
  const askHim = () => {
    setAsked(true);
    question.current!.showModal();
  };

  const says = (
    <p role="status" className="sr-only">
      {note
        ? note
        : still
        ? voice.cut
        : lost > 1 && !picture
        ? "The connection was lost. We are trying again."
        : picture
          ? (notThere ?? `${app} is running.`)
          : `${happens}${late ? ` ${TAKES_LONGER}.` : ""}`}
    </p>
  );
  return (
    <>
      {says}
      <look.View
        app={app}
        title={title}
        state={state}
        progress={progress}
        late={late}
        happens={happens}
        held={held}
        hello={hello}
        route={route}
        picture={picture}
        notThere={notThere}
        stopped={now === "app_stopped"}
        locked={locked}
        away={away}
        lost={note ?? offline}
        cut={still && !ending}
        warning={warning}
        question={question}
        onEnd={ask}
        onBack={askHim}
        two={two}
        onTwo={setTwo}
        keys={keys}
        onKeys={setKeys}
        keysHelp={keysHelp}
        wanted={keyboard}
        letter={letter}
        onLetter={setLetter}
        linked={linked}
        tell={tell}
        onRestart={restart}
        toApp={toApp}
      >
        <Phone
          ref={canvas}
          video={video}
          edges={glass}
          app={app}
          tell={tell}
          shown={picture}
          opens={picture && now === "launching"}
          locked={locked}
          two={two}
          keys={keys}
          keysHelp={keysHelp}
          onLost={() => setLetter(true)}
          onLeave={voice.leaves}
        />
      </look.View>
      {/* Here, so that it stays open when the picture comes. The button that opened it may be gone then. */}
      <look.Question
        ref={question}
        asked={asked}
        ends={runs ? "phone" : waits ? (state.none_can ? "order" : "line") : "start"}
        onEnd={() => setEnding(true)}
        onGoOn={toApp}
        onClose={() => {
          setAsked(false);
          toPicture();
        }}
      />
    </>
  );
}
