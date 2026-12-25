"use client";

import * as React from "react";
import { ArrowLeft, Hand, Keyboard, Power, RefreshCw, RotateCw } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { FocusedHeading } from "@/components/visitor-message";
import { demoState, isPhone, keepStart, recall, socketUrl } from "@/lib/demo/calls";
import { Connection } from "@/lib/demo/connection";
import { Fingers, other, type Point } from "@/lib/demo/fingers";
import { KeyFinger } from "@/lib/demo/key-finger";
import { goOn, isLate, type Progress } from "@/lib/demo/progress";
import { keyMessage, textMessages, typed, type DemoState, type FromServer, type Hello, type ToServer } from "@/lib/demo/protocol";
import { Screen } from "@/lib/demo/screen";
import { Ways, type Route } from "@/lib/demo/ways";
import {
  A_WAIT_ENDS,
  NOT_IN_THE_ANDROID_PHONE,
  NOT_THERE,
  REASONS,
  REFUSALS,
  TAKES_LONGER,
  UNHEARD,
  UNKNOWN,
  WHAT_A_BUILD_IS,
  clock,
  isKept,
  phoneOf,
  startTakes,
  stayHere,
  waitingFor,
  type Words,
} from "@/lib/demo/words";
import { platformOf } from "@/lib/platform";
import { useTitle } from "@/lib/use-title";
import { cn } from "@/lib/utils";

import { StartBar } from "./start-bar";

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
  const question = React.useRef<HTMLDialogElement>(null);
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
  const [ending, setEnding] = React.useState(false);
  const send = React.useRef<(m: ToServer) => void>(() => {});
  const tell = React.useCallback((m: ToServer) => send.current(m), []);
  const ends = React.useRef({ onOver, onElsewhere });
  ends.current = { onOver, onElsewhere };

  React.useEffect(() => {
    const over = (reason?: string) => ends.current.onOver(REASONS[reason ?? ""] ?? REFUSALS.failed!);
    const screen = new Screen(canvas.current!, video.current!, tell, () => {
      setPicture(true);
      ways.picture();
    });
    let opened = false;
    let gone = false;
    let back = 0;
    const message = (m: FromServer) => {
      switch (m.t) {
        case "demo":
          if (m.state === "ended") over(m.reason);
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
          if (Date.now() - back < BACK_FOR) tell({ t: "stay" });
        }
        if (tries === 0 || tries % ASK_AFTER !== 0) return;
        void demoState(buildUrl, id, viewerKey).then((a) => {
          if (gone) return;
          if (a.ok && a.value.state === "ended") over(a.value.reason);
          else if (a.ok) setBlocked(!opened); // the service is there, and only the socket is not
          else if (a.refused === "not_found") ends.current.onOver(UNKNOWN);
        });
      },
      closed(why) {
        if (why === "elsewhere") return ends.current.onElsewhere();
        if (why === "unknown") return ends.current.onOver(UNKNOWN);
        // The state came before, unless it was lost on the way.
        void demoState(buildUrl, id, viewerKey).then((a) => {
          if (!gone) over(a.ok ? a.value.reason : "interrupted");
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

  // Also when the line comes back.
  React.useEffect(() => {
    if (ending && lost === 0) tell({ t: "end" });
  }, [ending, lost, tell]);
  // Without an answer it is over for the visitor all the same: a machine without him is deleted.
  React.useEffect(() => {
    if (!ending) return;
    const t = setTimeout(() => ends.current.onOver(UNHEARD), 3000);
    return () => clearTimeout(t);
  }, [ending]);

  // The visitor may be in another tab while the machine starts, and the time runs from the first picture.
  const app = state?.app ?? "The app";
  const idle = warning?.reason === "idle";
  const waits = state?.state === "waiting";
  useTitle(idle ? "Are you still there?" : picture ? `${app} is ready` : waits ? "Waiting for a Mac" : "Your demo is starting");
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
  const late = progress !== undefined && isLate(progress);
  const now = again ? "launching" : device;
  const notThere = picture ? NOT_THERE[now ?? ""] : undefined;
  const wide = hello !== undefined && hello.width > hello.height;

  return (
    <div
      className={cn(
        "container-page gap-x-12 gap-y-4 py-4 lg:py-8",
        picture ? "grid lg:grid-cols-[minmax(0,1fr)_20rem] lg:grid-rows-[auto_1fr]" : "max-w-3xl",
      )}
    >
      <p role="status" className="sr-only">
        {lost > 1
          ? "The connection was lost. We are trying again."
          : picture
            ? (notThere ?? `${app} is running.`)
            : `${happens}${late ? ` ${TAKES_LONGER}.` : ""}`}
      </p>

      <div className="lg:col-start-2">
        <div className="flex items-baseline justify-between gap-4">
          <FocusedHeading className="min-w-0 truncate text-xl font-semibold tracking-tight">
            {picture ? app : waits ? `Waiting to start ${app}` : `${app} is starting`}
          </FocusedHeading>
          {picture && state?.left_seconds !== undefined && (
            <p className="shrink-0 text-sm text-muted-foreground">
              <Countdown from={state.left_seconds} at={state.at} /> left <span aria-hidden="true">·</span>{" "}
              <span className="sr-only">Connection: </span>
              {route === "direct" ? "direct" : "through iogrid"}
            </p>
          )}
        </div>
        <Notices onTop={picture}>
          {lost > 1 && (
            <Notice>
              {blocked
                ? "Your network does not let this page keep a connection open. Another network may help."
                : `The connection was lost. We are trying again.${state ? isKept(state) : ""}`}
            </Notice>
          )}
          {warning && <Warning key={warning.at} {...warning} onStay={() => tell({ t: "stay" })} />}
          {/* On the picture, also where that has a column of its own. Without a line nobody knows, and the next one says it again. */}
          {lost < 2 && notThere && <Notice className="lg:relative lg:-left-[11.5rem] lg:top-20">{notThere}</Notice>}
        </Notices>
      </div>

      {!picture && <Waiting state={state} progress={progress} happens={happens} held={held} />}

      <div className={cn("flex items-start justify-center lg:col-start-1 lg:row-span-2 lg:row-start-1", !picture && "hidden")}>
        <Phone ref={canvas} video={video} app={app} tell={tell} opens={picture && now === "launching"} two={two} keys={keys} keysHelp={keysHelp} />
      </div>

      {picture ? (
        <Tools
          tell={tell}
          phone={phoneOf(hello)}
          android={hello !== undefined && platformOf(hello) === "android"}
          wide={wide}
          keyboard={keyboard}
          two={two}
          onTwo={setTwo}
          keys={keys}
          keysHelp={keysHelp}
          onKeys={setKeys}
          onRestart={() => {
            tell({ t: "restart" });
            setAgain(true); // until the next state, which a new line begins with too
          }}
          onEnd={() => question.current!.showModal()}
        />
      ) : (
        <div className="mt-6">
          <End text="Stop waiting" className="w-full sm:w-auto" onEnd={() => question.current!.showModal()} />
        </div>
      )}
      {/* Here, so that it stays open when the picture comes. The button that opened it may be gone then. */}
      <Question ref={question} onEnd={() => setEnding(true)} onClose={toPicture} />
    </div>
  );
}

/** Seconds that go down or up by themselves. A screen reader does not read each of them. */
function Countdown({ from, at, up = false }: { from: number; at: number; up?: boolean }) {
  const [now, setNow] = React.useState(at);
  React.useEffect(() => {
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [at]);
  const gone = (now - at) / 1000;
  return (
    <span role="timer" className="tabular-nums">
      {clock(up ? from + gone : from - gone)}
    </span>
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

function Notice({ className, children }: { className?: string; children: React.ReactNode }) {
  return <p className={cn("mt-3 rounded-md border border-border bg-muted px-4 py-3 text-sm", className)}>{children}</p>;
}

function Warning({ reason, seconds, at, onStay }: { reason: string; seconds: number; at: number; onStay(): void }) {
  const idle = reason === "idle";
  return (
    <div role="alert" className="mt-3 rounded-md border-2 border-warning bg-background px-4 py-3 text-sm">
      <p>
        <strong className="font-semibold">{idle ? "Are you still there?" : "Time is almost up."}</strong>{" "}
        <span className="sr-only">The demo ends in {seconds} seconds.</span>
        <span aria-hidden="true">
          The demo ends in <Countdown from={seconds} at={at} />.
        </span>
      </p>
      {idle && (
        <Button size="sm" className="mt-3" onClick={onStay}>
          I am still here
        </Button>
      )}
    </div>
  );
}

interface WaitingProps {
  state?: DemoState & { at: number };
  progress?: Progress;
  happens: string;
  held: boolean;
}

function Waiting({ state, progress, happens, held }: WaitingProps) {
  const inLine = state?.state === "waiting";
  return (
    <div className="mt-6 rounded-lg border border-border p-4 sm:p-6">
      <p className="text-lg font-medium">{happens}</p>
      {inLine && Boolean(state.builds_before) && <p className="mt-1 text-muted-foreground">{WHAT_A_BUILD_IS}</p>}
      <StartBar progress={progress} />
      {inLine && (
        <p className="mt-4 text-sm text-muted-foreground">
          {startTakes(state)} {A_WAIT_ENDS} You have been waiting for <Countdown from={state.waited_seconds} at={state.at} up />.
        </p>
      )}
      {state && <p className="mt-4 text-sm">{stayHere(state, isPhone(), held)}</p>}
      {state && platformOf(state) === "android" && <p className="mt-4 text-sm">{NOT_IN_THE_ANDROID_PHONE}</p>}
    </div>
  );
}

interface PhoneProps {
  /** On the canvas while the pictures come directly (screen.ts). */
  video: React.Ref<HTMLVideoElement>;
  app: string;
  tell(m: ToServer): void;
  /** The app is not there yet, and the picture is the old one. */
  opens: boolean;
  /** One pointer is two fingers. */
  two: boolean;
  /** The arrow keys and Enter are a finger. */
  keys: boolean;
  /** The id of the text that says so. */
  keysHelp: string;
}

/** So often the relay hears that the point of the keys moves: that is no touch, but he is there. */
const STAY_EVERY = 10_000;

/** The screen of the phone. */
const Phone = React.forwardRef<HTMLCanvasElement, PhoneProps>(function Phone({ video, app, tell, opens, two, keys, keysHelp }, ref) {
  const own = React.useRef<HTMLCanvasElement>(null);
  React.useImperativeHandle(ref, () => own.current!);
  const help = React.useId();
  const [pair, setPair] = React.useState<Point[]>([]);
  const [point, setPoint] = React.useState<Point>({ x: 0.5, y: 0.5 });
  const { fingers, keyFinger } = React.useMemo(() => {
    const place = () => own.current!.getBoundingClientRect();
    const fingers = new Fingers(place, tell, setPair);
    let told = 0;
    const moved = (at: Point) => {
      setPoint(at);
      if (Date.now() - told < STAY_EVERY) return;
      told = Date.now();
      tell({ t: "stay" });
    };
    return { fingers, keyFinger: new KeyFinger(place, fingers, moved) };
  }, [tell]);
  fingers.two = two;
  fingers.off = opens;

  React.useEffect(() => {
    const leave = () => fingers.liftAll();
    window.addEventListener("blur", leave);
    return () => {
      window.removeEventListener("blur", leave);
      keyFinger.stop();
    };
  }, [fingers, keyFinger]);
  React.useEffect(() => {
    if (opens) fingers.liftAll();
  }, [opens, fingers]);

  const marks = pair.length > 0 ? pair : keys ? (two ? [point, other(point)] : [point]) : [];

  return (
    <div className="relative rounded-[2.25rem] border border-border bg-neutral-900 p-2.5">
      <canvas
        ref={own}
        tabIndex={0}
        role="application"
        aria-label={`Screen of ${app}`}
        aria-describedby={`${help} ${keysHelp}`}
        className="block h-auto max-h-[max(16rem,calc(100dvh-17rem))] w-auto max-w-full cursor-pointer touch-none select-none rounded-[1.75rem] outline-none focus-visible:ring-4 focus-visible:ring-ring lg:max-h-[max(20rem,calc(100dvh-11rem))]"
        onPointerDown={(e) => {
          if (e.button !== 0) return;
          e.currentTarget.setPointerCapture(e.pointerId);
          fingers.press(e);
        }}
        onPointerMove={(e) => fingers.move(e)}
        onPointerUp={(e) => fingers.lift(e)}
        onPointerCancel={(e) => fingers.lift(e)}
        onLostPointerCapture={(e) => fingers.lift(e)}
        onContextMenu={(e) => e.preventDefault()}
        onKeyDown={(e) => {
          // Alone it would open the menu of some browsers. Here it is for two fingers.
          if (e.key === "Alt") return e.preventDefault();
          const m = keyMessage(e.nativeEvent);
          if (!m) return;
          e.preventDefault();
          if (!(keys && m.t === "key" && keyFinger.press(m.key, e))) tell(m);
        }}
        onKeyUp={(e) => {
          if (e.key === "Enter") keyFinger.lift();
        }}
        onBlur={() => keyFinger.stop()}
        onPaste={(e) => textMessages(e.clipboardData.getData("text")).forEach(tell)}
      />
      {/* Never quite unseen: browsers do not start such a video, and do not say when its first picture is there. */}
      <video
        ref={video}
        muted
        playsInline
        aria-hidden="true"
        className="pointer-events-none absolute left-2.5 top-2.5 h-[calc(100%-1.25rem)] w-[calc(100%-1.25rem)] rounded-[1.75rem] object-fill opacity-[0.01]"
      />
      {marks.map((p, i) => (
        <Finger key={i} at={p} />
      ))}
      <p id={help} className="sr-only">
        A live picture of the app. A screen reader cannot read what is in it. Press Tab to leave the screen.
        {!keys && " Keys you press go to the app. To tap and swipe with keys, press the “Tap with keys” button after the screen."}
      </p>
    </div>
  );
});

/** Shows where a finger is while one pointer is two, or where the point of the keys is. */
function Finger({ at }: { at: Point }) {
  const place = (part: number) => `calc(0.625rem + ${part} * (100% - 1.25rem))`; // inside the frame
  return (
    <span
      aria-hidden="true"
      style={{ left: place(at.x), top: place(at.y) }}
      className="pointer-events-none absolute -ml-4 -mt-4 h-8 w-8 rounded-full border-2 border-white bg-neutral-900/50"
    />
  );
}

/** The buttons and the text field. */
function Tools(props: {
  tell(m: ToServer): void;
  /** What the phone is called. */
  phone: string;
  /** Its own button to go back is not in the picture: that is the app, and nothing else of the phone. */
  android: boolean;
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
  const { tell, phone, android, wide, keyboard, two, onTwo, keys, keysHelp, onKeys, onRestart, onEnd } = props;
  return (
    <div className="space-y-5 lg:col-start-2">
      <div>
        <div role="group" aria-label={phone} className="grid grid-cols-2 gap-2">
          {android && (
            <Button variant="secondary" size="lg" onClick={() => tell({ t: "button", name: "back" })}>
              <ArrowLeft aria-hidden="true" className="h-4 w-4" /> Back
            </Button>
          )}
          <Button variant="secondary" size="lg" className={android ? undefined : "col-span-2"} onClick={() => tell({ t: "rotate", to: wide ? "portrait" : "landscape" })}>
            <RotateCw aria-hidden="true" className="h-4 w-4" /> Turn
          </Button>
          <Switch on={two} onChange={onTwo}>
            <Hand aria-hidden="true" className="h-4 w-4" /> Two fingers
          </Switch>
          <Switch on={keys} onChange={onKeys}>
            <Keyboard aria-hidden="true" className="h-4 w-4" /> Tap with keys
          </Switch>
          <Button variant="secondary" size="lg" className="col-span-2" onClick={onRestart}>
            <RefreshCw aria-hidden="true" className="h-4 w-4" /> Start the app again
          </Button>
          <End text="End" onEnd={onEnd} className="col-span-2" />
        </div>
        {/* A screen reader says it when it changes, and again with the screen. */}
        <p id={keysHelp} role="status" className="text-sm [&:not(:empty)]:mt-3">
          {keys &&
            "You are tapping with keys. The arrow keys move the point. Enter taps, and holds for as long as you keep it pressed. Shift and an arrow key swipe. All other keys type into the app."}
        </p>
      </div>
      <TypeField tell={tell} wanted={keyboard} />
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

/** A button that stays pressed. */
function Switch({ on, onChange, children }: { on: boolean; onChange(on: boolean): void; children: React.ReactNode }) {
  return (
    <Button
      variant="secondary"
      size="lg"
      aria-pressed={on}
      className="px-2 aria-pressed:border-primary aria-pressed:bg-accent aria-pressed:text-accent-foreground"
      onClick={() => onChange(!on)}
    >
      {children}
    </Button>
  );
}

/** Types into the app. A phone shows its keyboard only for a text field, and only after a tap on it. */
function TypeField({ tell, wanted }: { tell(m: ToServer): void; wanted: boolean }) {
  const field = React.useRef<HTMLInputElement>(null);
  const before = React.useRef("");
  const id = React.useId();
  const enter = () => {
    tell({ t: "key", key: "enter" });
    field.current!.value = before.current = "";
  };
  return (
    <div>
      <label htmlFor={id} className="text-sm font-medium">
        Type into the app
      </label>
      <div className="mt-1.5 flex gap-2">
        <Input
          id={id}
          ref={field}
          className={cn("h-11 min-w-0 text-base", wanted && "border-primary")}
          aria-describedby={`${id}-hint`}
          autoComplete="off"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          enterKeyHint="enter"
          onInput={(e) => {
            const { value } = e.currentTarget;
            typed(before.current, value).forEach(tell);
            before.current = value;
          }}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing) return;
            if (e.key === "Enter") enter();
            else if (e.key === "Escape") tell({ t: "key", key: "escape" });
            else if (e.key === "Backspace" && e.currentTarget.value === "") tell({ t: "key", key: "delete" });
          }}
        />
        <Button variant="secondary" size="lg" className="px-3" onClick={() => tell({ t: "key", key: "delete" })}>
          Delete
        </Button>
        <Button variant="secondary" size="lg" className="px-3" onClick={enter}>
          Enter
        </Button>
      </div>
      <p id={`${id}-hint`} role="status" className="mt-1.5 min-h-5 text-sm text-muted-foreground">
        {wanted ? "The app is waiting for text." : ""}
      </p>
      <p className="text-sm text-muted-foreground">
        After Delete or Enter, the keyboard in the picture may disappear. It comes back with the next letter you type, or
        when you tap the field in the app.
      </p>
    </div>
  );
}

function End({ text, className, onEnd }: { text: string; className?: string; onEnd(): void }) {
  return (
    <Button variant="secondary" size="lg" className={className} onClick={onEnd}>
      <Power aria-hidden="true" className="h-4 w-4" /> {text}
    </Button>
  );
}

/** Before the end: the next demo has to wait for a machine again. */
const Question = React.forwardRef<HTMLDialogElement, { onEnd(): void; onClose(): void }>(function Question({ onEnd, onClose }, ref) {
  const dialog = React.useRef<HTMLDialogElement>(null);
  React.useImperativeHandle(ref, () => dialog.current!);
  const title = React.useId();
  return (
    <dialog
      ref={dialog}
      onClose={onClose}
      aria-labelledby={title}
      className="m-auto max-w-sm rounded-lg border border-border bg-background p-6 text-foreground backdrop:bg-neutral-900/60"
    >
      <h2 id={title} className="text-lg font-semibold">
        End the demo?
      </h2>
      <p className="mt-2 text-muted-foreground">The machine will be deleted, with everything in it. Starting again will take time.</p>
      <div className="mt-6 flex gap-2">
        <Button
          onClick={() => {
            dialog.current!.close();
            onEnd();
          }}
        >
          End it
        </Button>
        <Button variant="secondary" onClick={() => dialog.current!.close()}>
          Keep going
        </Button>
      </div>
    </dialog>
  );
});
