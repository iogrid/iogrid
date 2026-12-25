"use client";

import * as React from "react";
import { Power } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import type { Progress } from "@/lib/demo/progress";
import { isPhone } from "@/lib/demo/calls";
import { typed, type DemoState, type ToServer } from "@/lib/demo/protocol";
import type { Route } from "@/lib/demo/ways";
import { LEAVE_IT_OPEN, LOCKED, clock, stayHere } from "@/lib/demo/words";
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

/** Which way the picture comes. */
export function Status({ route, className }: { route: Route; className?: string }) {
  return (
    <p className={cn("text-sm text-muted-foreground", className)}>
      <span className="sr-only">Connection: </span>
      {route === "direct" ? "direct" : "through iogrid"}
    </p>
  );
}

export function Notice({ className, children }: { className?: string; children: React.ReactNode }) {
  return <p className={cn("mt-3 rounded-md border border-border bg-muted px-4 py-3 text-sm", className)}>{children}</p>;
}

/** Only a maker who has set an end for a demo that nobody uses has it asked. */
export function Warning({ seconds, at, onStay }: { seconds: number; at: number; onStay(): void }) {
  return (
    <div role="alert" className="mt-3 rounded-md border-2 border-warning bg-background px-4 py-3 text-sm">
      <p>
        <strong className="font-semibold">Are you still there?</strong>{" "}
        <span className="sr-only">The demo ends in {seconds} seconds.</span>
        <span aria-hidden="true">
          The demo ends in <Countdown from={seconds} at={at} />.
        </span>
      </p>
      <Button size="sm" className="mt-3" onClick={onStay}>
        I am still here
      </Button>
    </div>
  );
}

export interface WaitingProps {
  state?: DemoState & { at: number };
  progress?: Progress;
  happens: string;
  held: boolean;
  /** It takes longer than such a start should. */
  late: boolean;
  /** His machine has no line, and nobody knows for how long: no bar can say how far it is. */
  away?: boolean;
}

export function Waiting({ state, progress, happens, held, late, away }: WaitingProps) {
  return (
    <div>
      <p className="text-lg font-medium">{happens}</p>
      {!away && <StartBar progress={progress} late={late} />}
      {state?.state === "waiting" && (
        <p className="mt-4 text-sm text-muted-foreground">
          You have been waiting for <Countdown from={state.waited_seconds} at={state.at} up />.
        </p>
      )}
      <p className="mt-4 text-sm">{isPhone() ? stayHere(held) : LEAVE_IT_OPEN}</p>
    </div>
  );
}

/**
 * Types into the app. A phone shows its keyboard only for a text field, and only after a tap on it.
 * `locked`: the phone cannot be reached. What is in the field stays, and nothing new comes in that would be lost.
 */
export function TypeField({ tell, wanted, locked }: { tell(m: ToServer): void; wanted: boolean; locked: boolean }) {
  const field = React.useRef<HTMLInputElement>(null);
  const before = React.useRef("");
  // It is there because he has just asked for it.
  React.useEffect(() => field.current!.focus(), []);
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
      <p id={`${id}-hint`} role="status" className={cn("text-sm text-muted-foreground", (wanted || locked) && "mt-1.5 min-h-5")}>
        {locked ? LOCKED : wanted ? "The app is waiting for text." : ""}
      </p>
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
  React.useImperativeHandle(ref, () => dialog.current!, []);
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
