"use client";

import * as React from "react";
import { ArrowLeft, Hand, Keyboard, RefreshCw, RotateCw } from "lucide-react";

import { Button } from "@/components/ui/button";
import { FocusedHeading } from "@/components/visitor-message";
import { demoState, isPhone, keepStart, recall, remember, socketUrl } from "@/lib/demo/calls";
import { Connection } from "@/lib/demo/connection";
import { Edges } from "@/lib/demo/edges";
import { goOn, isLate } from "@/lib/demo/progress";
import { isCut, type DemoState, type FromServer, type Hello, type ToServer } from "@/lib/demo/protocol";
import { Screen } from "@/lib/demo/screen";
import { Ways, type Route } from "@/lib/demo/ways";
import {
  ENDING,
  NOT_ENDED,
  NOT_IN_THE_ANDROID_PHONE,
  NOT_THERE,
  STILL_ENDING,
  TAKES_LONGER,
  THE_APP,
  UNKNOWN,
  ended,
  isKept,
  phoneOf,
  waitingFor,
  type Words,
  untilWhen,
} from "@/lib/demo/words";
import { platformOf } from "@/lib/platform";
import { useTitle } from "@/lib/use-title";
import { cn } from "@/lib/utils";

import { FullView } from "./full-view";
import { End, EndIt, Notice, Question, Status, Switch, TypeField, Waiting, Warning } from "./parts";
import { Phone } from "./phone";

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
  onOver(words: Words): void;
  onElsewhere(): void;
}

/** After so many tries in a row the page asks without the socket. */
const ASK_AFTER = 4;

/** So long after he came back a new connection says that he is here. */
const BACK_FOR = 30_000;

/** The demo from "Start" to its end: the line, the picture, and all that one can do. */
export function Player({ buildUrl, id, viewerKey, first, held, apart, onOver, onElsewhere }: Props) {
  const canvas = React.useRef<HTMLCanvasElement>(null);
  const video = React.useRef<HTMLVideoElement>(null);
  const glass = React.useRef<HTMLCanvasElement>(null);
  const question = React.useRef<HTMLDialogElement>(null);
  /** On a phone the app has the whole screen. */
  const [full] = React.useState(isPhone);
  const [state, setState] = React.useState(first && { ...first, at: Date.now() });
  const [hello, setHello] = React.useState<Hello>();
  const [device, setDevice] = React.useState<string>();
  const [progress, setProgress] = React.useState(() => goOn(recall().start, Date.now(), first));
  /** He wants the app started again, and the device has not answered yet: it may be at something else. */
  const [again, setAgain] = React.useState(false);
  const [keyboard, setKeyboard] = React.useState(false);
  const [warning, setWarning] = React.useState<{ reason: string; seconds: number; at: number }>();
  const [picture, setPicture] = React.useState(false);
  const [route, setRoute] = React.useState<Route>("relay");
  const [lost, setLost] = React.useState(0);
  const [blocked, setBlocked] = React.useState(false);
  const [two, setTwo] = React.useState(false);
  const [keys, setKeys] = React.useState(false);
  const keysHelp = React.useId();
  const [ending, setEnding] = React.useState(() => recall().ending === true);
  const wants = React.useRef(ending); // the same, for the connection
  /** That takes longer than it should. */
  const [slow, setSlow] = React.useState(false);
  const send = React.useRef<(m: ToServer) => void>(() => {});
  const tell = React.useCallback((m: ToServer) => send.current(m), []);
  const ends = React.useRef({ onOver, onElsewhere });
  ends.current = { onOver, onElsewhere };

  React.useEffect(() => {
    const over = (m: Pick<DemoState, "reason" | "idle_seconds">) => ends.current.onOver(ended(m));
    const edges = glass.current ? new Edges(glass.current, glass.current.parentElement!) : undefined;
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
        case "warning":
          return setWarning(m.reason === "none" ? undefined : { ...m, at: Date.now() });
        default:
          return ways.message(m);
      }
    };
    const connection = new Connection(socketUrl(buildUrl, id), viewerKey, {
      message,
      picture: (p) => screen.picture(p),
      anew: () => ways.anew(),
      link(link, tries) {
        opened ||= link === "open";
        setLost(tries);
        if (tries > 0) setWarning(undefined); // the next connection says it again if it is still so
        if (link === "open") {
          setBlocked(false);
          // The service may have another pod now, which knows nothing of it.
          if (wants.current) tell({ t: "end" });
          else if (Date.now() - back < BACK_FOR) tell({ t: "stay" });
        }
        if (tries === 0 || tries % ASK_AFTER !== 0) return;
        void demoState(buildUrl, id, viewerKey).then((a) => {
          if (gone) return;
          if (a.ok && a.value.state === "ended") over(a.value);
          else if (a.ok) setBlocked(!opened); // the service is there, and only the socket is not
          else if (a.refused === "not_found") ends.current.onOver(UNKNOWN);
        });
      },
      closed(why) {
        if (why === "elsewhere") return ends.current.onElsewhere();
        if (why === "unknown") return ends.current.onOver(UNKNOWN);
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
    const ways = new Ways(video.current!, (m) => connection.send(m), goes, !apart);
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
      edges?.close();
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
    if (progress && progress.step !== recall().start?.step) keepStart(progress);
  }, [progress]);

  const end = () => {
    setEnding(true);
    wants.current = true;
    remember({ ...recall(), ending: true }); // so a page that is loaded again goes on with it
    tell({ t: "end" });
  };
  React.useEffect(() => {
    setSlow(false);
    if (!ending || lost > 0) return;
    const t = setTimeout(() => setSlow(true), 3000);
    return () => clearTimeout(t);
  }, [ending, lost]);

  // The visitor may be in another tab while the machine starts, and the time runs from the first picture.
  const app = state?.app ?? THE_APP;
  const idle = warning?.reason === "idle";
  const waits = state?.state === "waiting";
  /** The machine has no line, and that takes long. */
  const away = device === "away";
  useTitle(ending ? "Ending the demo" : idle ? "Are you still there?" : away ? "The phone has no connection" : picture ? `${app} is ready` : waits ? "Waiting for a Mac" : "Your demo is starting");
  // The keyboard goes to the picture, unless it is in use somewhere else.
  const toPicture = React.useCallback(() => {
    const now = document.activeElement;
    if (!now || now === document.body || now.tagName === "H1") canvas.current?.focus({ preventScroll: true });
  }, []);
  React.useEffect(() => {
    if (picture) toPicture();
  }, [picture, toPicture]);
  React.useEffect(() => {
    if (keys) canvas.current?.focus();
  }, [keys]);

  const happens = state ? waitingFor(state, device) : "We are looking for your demo.";
  const late = !away && progress !== undefined && isLate(progress);
  const now = again ? "launching" : device;
  const locked = isCut(now);
  const notThere = picture ? NOT_THERE[now ?? ""] : undefined;
  const wide = hello !== undefined && hello.width > hello.height;

  const runs = picture || state?.state === "running"; // the page may have been loaded again
  const title = runs ? app : waits ? `Waiting to start ${app}` : `${app} is starting`;
  const unended = !ending ? undefined : lost > 0 ? NOT_ENDED : slow ? STILL_ENDING : ENDING;
  const offline = unended
    ? unended
    : lost < 2
      ? undefined
      : blocked
        ? "Your network does not let this page keep a connection open. Another network may help."
        : `The connection was lost. We are trying again.${state ? isKept(state) : ""}`;
  const restart = () => {
    tell({ t: "restart" });
    setAgain(true); // until the next state, which a new line begins with too
  };

  const says = (
    <p role="status" className="sr-only">
      {unended
        ? unended
        : lost > 1
          ? "The connection was lost. We are trying again."
          : picture
            ? (notThere ?? `${app} is running.`)
            : `${happens}${late ? ` ${TAKES_LONGER}.` : ""}`}
    </p>
  );
  const phone = (
    <Phone
      ref={canvas}
      video={video}
      edges={full ? glass : undefined}
      app={app}
      tell={tell}
      opens={picture && now === "launching"}
      locked={locked}
      two={two}
      keys={keys}
      keysHelp={keysHelp}
    />
  );
  // Here, so that it stays open when the picture comes. The button that opened it may be gone then.
  const asks = <Question ref={question} onEnd={end} onClose={toPicture} />;

  if (full) {
    return (
      <>
        {says}
        <FullView
          app={app}
          title={title}
          state={state}
          progress={progress}
          happens={happens}
          held={held}
          hello={hello}
          route={route}
          picture={picture}
          notThere={notThere}
          stopped={now === "app_stopped"}
          locked={locked}
          away={away}
          lost={offline}
          warning={warning}
          question={question}
          two={two}
          onTwo={setTwo}
          keys={keys}
          onKeys={setKeys}
          keysHelp={keysHelp}
          wanted={keyboard}
          tell={tell}
          onRestart={restart}
          toApp={() => canvas.current?.focus({ preventScroll: true })}
        >
          {phone}
        </FullView>
        {asks}
      </>
    );
  }
  return (
    <div
      className={cn(
        "container-page gap-x-12 gap-y-4 py-4 lg:py-8",
        picture ? "grid lg:grid-cols-[minmax(0,1fr)_20rem] lg:grid-rows-[auto_1fr]" : "max-w-3xl",
      )}
    >
      {says}

      <div className="lg:col-start-2">
        <div className="flex items-baseline justify-between gap-4">
          <FocusedHeading className="min-w-0 truncate text-xl font-semibold tracking-tight">
            {title}
          </FocusedHeading>
          {picture && <Status state={state} route={route} className="shrink-0" />}
        </div>
        <Notices onTop={picture}>
          {offline && <Notice>{offline}</Notice>}
          {warning && <Warning key={warning.at} {...warning} onStay={() => tell({ t: "stay" })} />}
          {/* On the picture, also where that has a column of its own. Without a line nobody knows, and the next one says it again. */}
          {!offline && notThere && (
            <Notice className="lg:relative lg:-left-[11.5rem] lg:top-20">
              {notThere}
              {away && <EndIt onClick={() => question.current!.showModal()} />}
            </Notice>
          )}
        </Notices>
      </div>

      {!picture && <Waiting state={state} progress={progress} happens={happens} held={held} away={away} />}

      <div className={cn("flex items-start justify-center lg:col-start-1 lg:row-span-2 lg:row-start-1", !picture && "hidden")}>
        {phone}
      </div>

      {picture ? (
        <Tools
          tell={tell}
          state={state}
          phone={phoneOf(hello)}
          android={hello !== undefined && platformOf(hello) === "android"}
          locked={locked}
          wide={wide}
          keyboard={keyboard}
          two={two}
          onTwo={setTwo}
          keys={keys}
          keysHelp={keysHelp}
          onKeys={setKeys}
          onRestart={restart}
          onEnd={() => question.current!.showModal()}
        />
      ) : (
        <div className="mt-6">
          <End text={runs ? undefined : "Stop waiting"} className="w-full sm:w-auto" onEnd={() => question.current!.showModal()} />
        </div>
      )}
      {asks}
    </div>
  );
}

/**
 * Beside the picture they lie on top of the page: he may have scrolled to the field for text, and
 * the picture must not move under his finger. The keyboard of a phone and a page that is made
 * larger with two fingers move what is seen inside of the page, so they go with it.
 */
function Notices({ onTop, children }: { onTop: boolean; children: React.ReactNode }) {
  const own = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    const seen = window.visualViewport;
    const { style } = own.current!;
    if (!onTop || !seen) return;
    const follow = () => {
      style.transform = `translate(${seen.offsetLeft}px, ${seen.offsetTop}px)`;
      style.width = `${seen.width}px`;
    };
    follow();
    for (const what of ["resize", "scroll"]) seen.addEventListener(what, follow);
    return () => {
      for (const what of ["resize", "scroll"]) seen.removeEventListener(what, follow);
    };
  }, [onTop]);
  return (
    <div ref={own} className={cn(onTop && "pointer-events-none fixed left-0 top-0 z-10 w-full px-4 [&>*]:pointer-events-auto [&>*]:mx-auto [&>*]:max-w-md")}>
      {children}
    </div>
  );
}

/** The buttons and the text field. */
function Tools(props: {
  tell(m: ToServer): void;
  state?: DemoState;
  /** What the phone is called. */
  phone: string;
  /** Its own button to go back is not in the picture: that is the app, and nothing else of the phone. */
  android: boolean;
  /** It cannot be reached. */
  locked: boolean;
  wide: boolean;
  keyboard: boolean;
  two: boolean;
  onTwo(on: boolean): void;
  keys: boolean;
  keysHelp: string;
  onKeys(on: boolean): void;
  onRestart(): void;
  onEnd(): void;
}) {
  const { tell, state, phone, android, locked, wide, keyboard, two, onTwo, keys, keysHelp, onKeys, onRestart, onEnd } = props;
  return (
    <div className="space-y-5 lg:col-start-2">
      <div>
        <div role="group" aria-label={phone} className="grid grid-cols-2 gap-2">
          {android && (
            <Button variant="secondary" size="lg" disabled={locked} onClick={() => tell({ t: "button", name: "back" })}>
              <ArrowLeft aria-hidden="true" className="h-4 w-4" /> Back
            </Button>
          )}
          <Button variant="secondary" size="lg" className={android ? undefined : "col-span-2"} disabled={locked} onClick={() => tell({ t: "rotate", to: wide ? "portrait" : "landscape" })}>
            <RotateCw aria-hidden="true" className="h-4 w-4" /> Turn
          </Button>
          <Switch on={two} onChange={onTwo}>
            <Hand aria-hidden="true" className="h-4 w-4" /> Two fingers
          </Switch>
          <Switch on={keys} onChange={onKeys}>
            <Keyboard aria-hidden="true" className="h-4 w-4" /> Tap with keys
          </Switch>
          <Button variant="secondary" size="lg" className="col-span-2" disabled={locked} onClick={onRestart}>
            <RefreshCw aria-hidden="true" className="h-4 w-4" /> Start the app again
          </Button>
          <End onEnd={onEnd} className="col-span-2" />
        </div>
        <p className="mt-2 text-sm text-muted-foreground">{untilWhen(state)}</p>
        {/* A screen reader says it when it changes, and again with the screen. */}
        <p id={keysHelp} role="status" className="text-sm [&:not(:empty)]:mt-3">
          {keys &&
            "You are tapping with keys. The arrow keys move the point. Enter taps, and holds for as long as you keep it pressed. Shift and an arrow key swipe. All other keys type into the app."}
        </p>
      </div>
      <TypeField tell={tell} wanted={keyboard} locked={locked} />
      <ul className="hidden list-disc space-y-1 pl-5 text-sm text-muted-foreground lg:block">
        <li>Click to tap. Hold and drag to swipe.</li>
        <li>Hold Alt (Option on a Mac) for two fingers.</li>
        <li>After you click the screen, your keyboard types into the app. Press Tab to leave the screen.</li>
        <li>No mouse? “Tap with keys” gives you a point that you move with the arrow keys.</li>
      </ul>
      {android && <p className="text-sm text-muted-foreground">{NOT_IN_THE_ANDROID_PHONE}</p>}
    </div>
  );
}
