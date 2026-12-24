"use client";

import * as React from "react";
import { Hand, Home, Power, RefreshCw, RotateCw } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { demoState, socketUrl } from "@/lib/demo/calls";
import { Connection } from "@/lib/demo/connection";
import { Fingers, type Point } from "@/lib/demo/fingers";
import { keyMessage, textMessages, typed, type DemoState, type FromServer, type Hello, type ToServer } from "@/lib/demo/protocol";
import { Screen } from "@/lib/demo/screen";
import { REASONS, REFUSALS, UNKNOWN, clock, typical, waitingFor, type Words } from "@/lib/demo/words";
import { cn } from "@/lib/utils";

import { FocusedHeading } from "./heading";

interface Props {
  buildUrl: string;
  id: string;
  viewerKey: string;
  /** What the start said. Not there after the page was loaded again. */
  first?: DemoState;
  onOver(words: Words): void;
  onElsewhere(): void;
}

/** After so many tries in a row the page asks without the socket. */
const ASK_AFTER = 4;

/** The demo from "Start" to its end: the line, the picture, and all that one can do. */
export function Player({ buildUrl, id, viewerKey, first, onOver, onElsewhere }: Props) {
  const canvas = React.useRef<HTMLCanvasElement>(null);
  const [state, setState] = React.useState(first && { ...first, at: Date.now() });
  const [hello, setHello] = React.useState<Hello>();
  const [device, setDevice] = React.useState<string>();
  const [keyboard, setKeyboard] = React.useState(false);
  const [warning, setWarning] = React.useState<{ reason: string; seconds: number; at: number }>();
  const [picture, setPicture] = React.useState(false);
  const [lost, setLost] = React.useState(0);
  const [blocked, setBlocked] = React.useState(false);
  const [two, setTwo] = React.useState(false);
  const [ending, setEnding] = React.useState(false);
  const send = React.useRef<(m: ToServer) => void>(() => {});
  const tell = React.useCallback((m: ToServer) => send.current(m), []);
  const ends = React.useRef({ onOver, onElsewhere });
  ends.current = { onOver, onElsewhere };

  React.useEffect(() => {
    const over = (reason?: string) => ends.current.onOver(REASONS[reason ?? ""] ?? REFUSALS.failed!);
    const screen = new Screen(canvas.current!, tell, () => setPicture(true));
    let opened = false;
    let gone = false;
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
          return setDevice(m.state);
        case "keyboard":
          return setKeyboard(m.shown);
        case "warning":
          return setWarning(m.reason === "none" ? undefined : { ...m, at: Date.now() });
      }
    };
    const connection = new Connection(socketUrl(buildUrl, id), viewerKey, {
      message,
      picture: (p) => screen.picture(p),
      link(link, tries) {
        opened ||= link === "open";
        setLost(tries);
        if (link === "open") setBlocked(false);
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
    send.current = (m) => connection.send(m);
    connection.start();
    return () => {
      gone = true;
      connection.stop();
      screen.close();
    };
  }, [buildUrl, id, viewerKey, tell]);

  // Without an answer it is over for the visitor all the same: a machine without him is deleted.
  React.useEffect(() => {
    if (!ending) return;
    tell({ t: "end" });
    const t = setTimeout(() => ends.current.onOver(REASONS.ended_by_visitor!), 3000);
    return () => clearTimeout(t);
  }, [ending, tell]);

  // The visitor may be in another tab while the machine starts, and the time runs from the first picture.
  const app = state?.app ?? "The app";
  React.useEffect(() => {
    document.title = picture ? `${app} is ready — iogrid` : "Your demo starts — iogrid";
  }, [picture, app]);
  React.useEffect(() => {
    const now = document.activeElement;
    if (picture && (!now || now === document.body || now.tagName === "H1")) canvas.current?.focus({ preventScroll: true });
  }, [picture]);

  const happens = state ? waitingFor(state, device) : "We look for your demo.";
  const wide = hello !== undefined && hello.width > hello.height;

  return (
    <div
      className={cn(
        "container-page gap-x-12 gap-y-4 py-4 lg:py-8",
        picture ? "grid lg:grid-cols-[minmax(0,1fr)_20rem] lg:grid-rows-[auto_1fr]" : "max-w-3xl",
      )}
    >
      <p role="status" className="sr-only">
        {lost > 1 ? "The connection was lost. We try again." : picture ? `${app} is running.` : happens}
      </p>

      <div className="lg:col-start-2">
        <div className="flex items-baseline justify-between gap-4">
          <FocusedHeading className="min-w-0 truncate text-xl font-semibold tracking-tight">
            {picture ? app : `${app} starts`}
          </FocusedHeading>
          {picture && state?.left_seconds !== undefined && (
            <p className="shrink-0 text-sm text-muted-foreground">
              <Countdown from={state.left_seconds} at={state.at} /> left
            </p>
          )}
        </div>
        {lost > 1 && (
          <Notice>
            {blocked
              ? "Your network does not let this page keep a connection open. Another network can help, for example the one of your phone."
              : "The connection was lost. We try again. Your app is kept for half a minute."}
          </Notice>
        )}
        {warning && <Warning key={warning.at} {...warning} onStay={() => tell({ t: "stay" })} />}
        {device === "app_stopped" && picture && <Notice>The app has stopped. Press “Start the app again”.</Notice>}
      </div>

      {!picture && <Waiting state={state} happens={happens} />}

      <div className={cn("flex items-start justify-center lg:col-start-1 lg:row-span-2 lg:row-start-1", !picture && "hidden")}>
        <Phone ref={canvas} app={app} tell={tell} two={two} />
      </div>

      {picture ? (
        <Tools tell={tell} wide={wide} keyboard={keyboard} two={two} onTwo={setTwo} onEnd={() => setEnding(true)} />
      ) : (
        <div className="mt-6">
          <End text="Stop waiting" onEnd={() => setEnding(true)} />
        </div>
      )}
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

function Notice({ children }: { children: React.ReactNode }) {
  return <p className="mt-3 rounded-md border border-border bg-muted px-4 py-3 text-sm">{children}</p>;
}

function Warning({ reason, seconds, at, onStay }: { reason: string; seconds: number; at: number; onStay(): void }) {
  const idle = reason === "idle";
  return (
    <div role="alert" className="mt-3 rounded-md border-2 border-warning px-4 py-3 text-sm">
      <p>
        <strong className="font-semibold">{idle ? "Are you still there?" : "The time is nearly over."}</strong>{" "}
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

function Waiting({ state, happens }: { state?: DemoState & { at: number }; happens: string }) {
  return (
    <div className="mt-6 rounded-lg border border-border p-6">
      <p className="flex items-center gap-3 text-lg font-medium">
        <span aria-hidden="true" className="h-3 w-3 shrink-0 animate-pulse rounded-full bg-primary motion-reduce:animate-none" />
        {happens}
      </p>
      {state && (
        <>
          <p className="mt-4">
            You have waited <Countdown from={state.waited_seconds} at={state.at} up />.
          </p>
          <p className="mt-1 text-muted-foreground">{typical(state)}</p>
        </>
      )}
      <p className="mt-4 text-sm text-muted-foreground">
        Leave this tab open. You can look at something else: the title of the tab changes when the app is ready.
      </p>
    </div>
  );
}

/** The screen of the iPhone. `two`: one pointer is two fingers. */
interface PhoneProps {
  app: string;
  tell(m: ToServer): void;
  two: boolean;
}

const Phone = React.forwardRef<HTMLCanvasElement, PhoneProps>(function Phone({ app, tell, two }, ref) {
  const own = React.useRef<HTMLCanvasElement>(null);
  React.useImperativeHandle(ref, () => own.current!);
  const help = React.useId();
  const [pair, setPair] = React.useState<Point[]>([]);
  const fingers = React.useMemo(() => new Fingers(() => own.current!.getBoundingClientRect(), tell, setPair), [tell]);
  fingers.two = two;

  React.useEffect(() => {
    const leave = () => fingers.liftAll();
    window.addEventListener("blur", leave);
    return () => window.removeEventListener("blur", leave);
  }, [fingers]);

  return (
    <div className="relative rounded-[2.25rem] border border-border bg-neutral-900 p-2.5">
      <canvas
        ref={own}
        tabIndex={0}
        role="application"
        aria-label={`Screen of ${app}`}
        aria-describedby={help}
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
          tell(m);
        }}
        onPaste={(e) => textMessages(e.clipboardData.getData("text")).forEach(tell)}
      />
      {pair.map((p, i) => (
        <Finger key={i} at={p} />
      ))}
      <p id={help} className="sr-only">
        A live picture of the app. A screen reader cannot read what is in it. Keys that you press go to the app. Tab
        leaves the screen.
      </p>
    </div>
  );
});

/** Shows where a finger is while one pointer is two. */
function Finger({ at }: { at: Point }) {
  const ref = React.useRef<HTMLSpanElement>(null);
  React.useLayoutEffect(() => {
    // Not as an attribute: the policy of the page takes no styles that are written into it.
    const s = ref.current!.style;
    s.left = `calc(0.625rem + ${at.x} * (100% - 1.25rem))`;
    s.top = `calc(0.625rem + ${at.y} * (100% - 1.25rem))`;
  });
  return (
    <span
      ref={ref}
      aria-hidden="true"
      className="pointer-events-none absolute -ml-4 -mt-4 h-8 w-8 rounded-full border-2 border-white bg-neutral-900/50"
    />
  );
}

/** The buttons and the text field. */
function Tools(props: {
  tell(m: ToServer): void;
  wide: boolean;
  keyboard: boolean;
  two: boolean;
  onTwo(on: boolean): void;
  onEnd(): void;
}) {
  const { tell, wide, keyboard, two, onTwo, onEnd } = props;
  return (
    <div className="space-y-5 lg:col-start-2">
      <div role="group" aria-label="iPhone" className="grid grid-cols-2 gap-2">
        <Button variant="secondary" size="lg" onClick={() => tell({ t: "button", name: "home" })}>
          <Home aria-hidden="true" className="h-4 w-4" /> Home
        </Button>
        <Button variant="secondary" size="lg" onClick={() => tell({ t: "rotate", to: wide ? "portrait" : "landscape" })}>
          <RotateCw aria-hidden="true" className="h-4 w-4" /> Turn
        </Button>
        <Button
          variant="secondary"
          size="lg"
          aria-pressed={two}
          className="aria-pressed:border-primary aria-pressed:bg-accent aria-pressed:text-accent-foreground"
          onClick={() => onTwo(!two)}
        >
          <Hand aria-hidden="true" className="h-4 w-4" /> Two fingers
        </Button>
        <End text="End" onEnd={onEnd} />
        <Button variant="secondary" size="lg" className="col-span-2" onClick={() => tell({ t: "restart" })}>
          <RefreshCw aria-hidden="true" className="h-4 w-4" /> Start the app again
        </Button>
      </div>
      <TypeField tell={tell} wanted={keyboard} />
      <ul className="hidden list-disc space-y-1 pl-5 text-sm text-muted-foreground lg:block">
        <li>Click to tap. Hold and move to swipe.</li>
        <li>Hold Alt (Option on a Mac) for two fingers.</li>
        <li>After a click on the screen, your keyboard types into the app. Tab leaves the screen.</li>
      </ul>
    </div>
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
        {wanted ? "The app waits for a text." : ""}
      </p>
    </div>
  );
}

/** Ends the demo, after a question: the next one has to wait for a machine again. */
function End({ text, onEnd }: { text: string; onEnd(): void }) {
  const dialog = React.useRef<HTMLDialogElement>(null);
  const title = React.useId();
  return (
    <>
      <Button variant="secondary" size="lg" className="w-full sm:w-auto" onClick={() => dialog.current!.showModal()}>
        <Power aria-hidden="true" className="h-4 w-4" /> {text}
      </Button>
      <dialog
        ref={dialog}
        aria-labelledby={title}
        className="m-auto max-w-sm rounded-lg border border-border bg-background p-6 text-foreground backdrop:bg-neutral-900/60"
      >
        <h2 id={title} className="text-lg font-semibold">
          End the demo?
        </h2>
        <p className="mt-2 text-muted-foreground">The machine is deleted, with everything in it. A new start takes time again.</p>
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
            Go on
          </Button>
        </div>
      </dialog>
    </>
  );
}
