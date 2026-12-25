"use client";

import * as React from "react";
import { Power } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import type { Progress } from "@/lib/demo/progress";
import { typed, type DemoState, type ToServer } from "@/lib/demo/protocol";
import type { Route } from "@/lib/demo/ways";
import { A_WAIT_ENDS, LEAVE_IT_OPEN, LOCKED, NOT_IN_THE_ANDROID_PHONE, WHAT_A_BUILD_IS, clock, startTakes, stayHere } from "@/lib/demo/words";
import { platformOf } from "@/lib/platform";
import { cn } from "@/lib/utils";

import { StartBar } from "./start-bar";

/** Seconds that go down or up by themselves. A screen reader does not read each of them. */
export function Countdown({ from, at, up = false }: { from: number; at: number; up?: boolean }) {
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

/** From here on the page says how much time is left. Before that a demo has no clock. */
const LAST = 120;

/**
 * The seconds that are left, near an end that the service has named. It names none for a demo that
 * goes on until its visitor ends it.
 */
export function useLast(state?: { left_seconds?: number; at: number }): number | undefined {
  const [last, setLast] = React.useState<number>();
  const until = state?.left_seconds === undefined ? undefined : state.at + state.left_seconds * 1000;
  React.useEffect(() => {
    if (until === undefined) return setLast(undefined);
    const look = () => {
      const left = Math.ceil((until - Date.now()) / 1000);
      setLast(left > LAST ? undefined : Math.max(left, 0));
    };
    look();
    const t = setInterval(look, 1000);
    return () => clearInterval(t);
  }, [until]);
  return last;
}

/** Near the end how much time is left, and always which way the picture comes. */
export function Status({ state, route, className }: { state?: DemoState & { at: number }; route: Route; className?: string }) {
  const last = useLast(state);
  return (
    <p className={cn("text-sm text-muted-foreground", className)}>
      {last !== undefined && (
        <>
          <span role="timer" className="tabular-nums">
            {clock(last)}
          </span>{" "}
          left <span aria-hidden="true">·</span>{" "}
        </>
      )}
      <span className="sr-only">Connection: </span>
      {route === "direct" ? "direct" : "through iogrid"}
    </p>
  );
}

export function Notice({ className, children }: { className?: string; children: React.ReactNode }) {
  return <p className={cn("mt-3 rounded-md border border-border bg-muted px-4 py-3 text-sm", className)}>{children}</p>;
}

export function Warning({ reason, seconds, at, onStay }: { reason: string; seconds: number; at: number; onStay(): void }) {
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

export interface WaitingProps {
  state?: DemoState & { at: number };
  progress?: Progress;
  happens: string;
  held: boolean;
  /** His machine has no line, and nobody knows for how long: no bar can say how far it is. */
  away?: boolean;
  /** On the whole screen of a phone: without a frame, and only what he needs to know now. */
  plain?: boolean;
}

export function Waiting({ state, progress, happens, held, away, plain }: WaitingProps) {
  const inLine = state?.state === "waiting";
  if (plain) {
    return (
      <div>
        <p className="text-lg font-medium">{happens}</p>
        {!away && <StartBar progress={progress} />}
        {inLine && (
          <p className="mt-4 text-sm text-muted-foreground">
            You have been waiting for <Countdown from={state.waited_seconds} at={state.at} up />.
          </p>
        )}
        <p className="mt-4 text-sm">{stayHere(held)}</p>
      </div>
    );
  }
  return (
    <div className="mt-6 rounded-lg border border-border p-4 sm:p-6">
      <p className="text-lg font-medium">{happens}</p>
      {inLine && Boolean(state.builds_before) && <p className="mt-1 text-muted-foreground">{WHAT_A_BUILD_IS}</p>}
      {!away && <StartBar progress={progress} />}
      {inLine && (
        <p className="mt-4 text-sm text-muted-foreground">
          {startTakes(state)} {A_WAIT_ENDS} You have been waiting for <Countdown from={state.waited_seconds} at={state.at} up />.
        </p>
      )}
      {state && <p className="mt-4 text-sm">{LEAVE_IT_OPEN}</p>}
      {state && platformOf(state) === "android" && <p className="mt-4 text-sm">{NOT_IN_THE_ANDROID_PHONE}</p>}
    </div>
  );
}

/** A button that stays pressed. */
export function Switch({ on, onChange, children }: { on: boolean; onChange(on: boolean): void; children: React.ReactNode }) {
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

/**
 * Types into the app. A phone shows its keyboard only for a text field, and only after a tap on it.
 * `locked`: the phone cannot be reached. What is in the field stays, and nothing new comes in that would be lost.
 */
export function TypeField({ tell, wanted, locked, full = false }: { tell(m: ToServer): void; wanted: boolean; locked: boolean; full?: boolean }) {
  const field = React.useRef<HTMLInputElement>(null);
  const before = React.useRef("");
  // On the whole screen it is there because he has just asked for it.
  React.useEffect(() => void (full && field.current!.focus()), [full]);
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
          readOnly={locked}
          onInput={(e) => {
            const { value } = e.currentTarget;
            typed(before.current, value).forEach(tell);
            before.current = value;
          }}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing || locked) return;
            if (e.key === "Enter") enter();
            else if (e.key === "Escape") tell({ t: "key", key: "escape" });
            else if (e.key === "Backspace" && e.currentTarget.value === "") tell({ t: "key", key: "delete" });
          }}
        />
        <Button variant="secondary" size="lg" className="px-3" disabled={locked} onClick={() => tell({ t: "key", key: "delete" })}>
          Delete
        </Button>
        <Button variant="secondary" size="lg" className="px-3" disabled={locked} onClick={enter}>
          Enter
        </Button>
      </div>
      <p id={`${id}-hint`} role="status" className={cn("text-sm text-muted-foreground", (wanted || locked || !full) && "mt-1.5 min-h-5")}>
        {locked ? LOCKED : wanted ? "The app is waiting for text." : ""}
      </p>
      {!full && (
        <p className="text-sm text-muted-foreground">
          After Delete or Enter, the keyboard in the picture may disappear. It comes back with the next letter you type, or
          when you tap the field in the app.
        </p>
      )}
    </div>
  );
}

export function End({ text = "End the demo", className, onEnd }: { text?: string; className?: string; onEnd(): void }) {
  return (
    <Button variant="secondary" size="lg" className={className} onClick={onEnd}>
      <Power aria-hidden="true" className="h-4 w-4" /> {text}
    </Button>
  );
}

/** In the notice that the phone may be away for long: whoever does not want to wait for it. */
export function EndIt({ onClick }: { onClick(): void }) {
  return (
    <Button variant="secondary" size="lg" className="mt-3 flex" onClick={onClick}>
      End it
    </Button>
  );
}

/** Before the end: the next demo has to wait for a machine again. */
export const Question = React.forwardRef<HTMLDialogElement, { onEnd(): void; onClose(): void }>(function Question({ onEnd, onClose }, ref) {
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
