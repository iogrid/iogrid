"use client";

import * as React from "react";
import { Power, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import type { Progress } from "@/lib/demo/progress";
import { isPhone } from "@/lib/demo/calls";
import { typed, type DemoState, type ToServer } from "@/lib/demo/protocol";
import { useVoice } from "@/lib/demo/voice";
import { LEAVE_IT_OPEN, LOCKED, clock, soon, soonExactly, stayHere } from "@/lib/demo/words";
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

export const NOTICE = "mt-3 rounded-md border border-border bg-muted px-4 py-3 text-sm";
export const Notice = ({ className, children }: { className?: string; children: React.ReactNode }) => <p className={cn(NOTICE, className)}>{children}</p>;

/** It was turned, and what is open on it stays as it is. The line is there before it says something: only then it is read aloud. */
export const Stays = ({ now, className }: { now: boolean; className: string }) => (
  <div role="status" className={now ? className : "sr-only"}>
    {now ? "What is open now does not turn." : null}
  </div>
);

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

/** What the relay has said about an end that comes soon, and when. */
export interface Warned {
  reason: string;
  seconds: number;
  at: number;
}

/** How long it still is, and whether he has to read about it: he can close that, and then it comes back once, in the last minute. */
export function useSoon(warned?: Warned) {
  const [now, setNow] = React.useState(0);
  const [closed, setClosed] = React.useState<{ end: number; last: boolean }>();
  const told = warned !== undefined;
  React.useEffect(() => {
    if (!told) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [told]);

  const { reason, seconds, at } = warned ?? { reason: "", seconds: 0, at: 0 };
  const end = at + seconds * 1000;
  const left = (end - Math.max(now, at)) / 1000;
  const last = left <= 60;
  // A new connection says the same again. Only an end that is much later is another one: there was credit meanwhile.
  const known = closed !== undefined && end < closed.end + 60_000 && (closed.last || !last);
  return { shown: told && !known, reason, left, last, close: () => setClosed({ end, last }) };
}

/** The phone ends soon, and nothing that he does in it moves that. So it is one calm line, which he can close. */
export function EndsSoon({ warned, toApp }: { warned?: Warned; toApp(): void }) {
  const { shown, reason, left, last, close } = useSoon(warned);
  const { because, buy } = useVoice();
  const why = because[reason];
  const buys = shown && reason === "no_credit" && buy;
  return (
    <div className={shown ? "mt-3 flex items-start gap-2 rounded-lg border border-border bg-background py-1 pl-4 pr-1 text-sm" : "sr-only"}>
      {/* It is there before it says something: only then a screen reader reads that out. Not each minute, because of the "timer". */}
      <div className="min-w-0 flex-1">
        <p role="status" className={buys ? "pt-3" : "py-3"}>
          {shown && (
            <React.Fragment key={`${last}`}>
              This phone ends <span role="timer">{(reason === "moving" ? soonExactly : soon)(left)}</span>
              {why && `: ${why}`}.{buys && " Buying keeps this phone open."}
            </React.Fragment>
          )}
        </p>
        {buys && (
          <a href={buys} target="_blank" rel="noopener" className="inline-flex min-h-11 items-center font-medium underline underline-offset-4">
            Buy tokens
          </a>
        )}
      </div>
      {shown && (
        <Button
          variant="ghost"
          size="icon"
          aria-label="Close this message"
          className="h-11 w-11 shrink-0"
          // He may be typing into the text field: the keyboard of his phone stays.
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => {
            close();
            if (!(document.activeElement instanceof HTMLInputElement)) toApp();
          }}
        >
          <X aria-hidden="true" className="h-5 w-5" />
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
  /** It takes longer than such a start should. */
  late: boolean;
  /** His machine has no line, and nobody knows for how long: no bar can say how far it is. */
  away?: boolean;
}

export function Waiting({ state, progress, happens, held, late, away }: WaitingProps) {
  const line = !state?.none_can; // else there is nothing to count
  return (
    <div>
      <p className="text-lg font-medium">{happens}</p>
      {!away && line && <StartBar progress={progress} late={late} />}
      {state?.state === "waiting" && line && (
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
 * `pastes`: he has come to paste something.
 */
export function TypeField({ tell, wanted, locked, pastes }: { tell(m: ToServer): void; wanted: boolean; locked: boolean; pastes: boolean }) {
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
          placeholder={pastes ? "Paste here" : undefined}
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

export function End({ text, className, onEnd }: { text?: string; className?: string; onEnd(): void }) {
  const { end } = useVoice();
  return (
    <Button variant="secondary" size="lg" className={className} onClick={onEnd}>
      <Power aria-hidden="true" className="h-4 w-4" /> {text ?? end}
    </Button>
  );
}

/** In the notice that the phone may be away for long: whoever does not want to wait for it. */
export function EndIt({ onClick }: { onClick(): void }) {
  const { question } = useVoice();
  return (
    <Button variant="secondary" size="lg" className="mt-3 flex" onClick={onClick}>
      {question.yes}
    </Button>
  );
}

interface QuestionProps {
  onEnd(): void;
  /** He goes on. What he does next may belong somewhere else than to the button that asked. */
  onGoOn?(): void;
  onClose(): void;
  /** It is open. */
  asked?: boolean;
  /** What ends by it: his place in the line, an order that nothing connected can run, a phone that starts, or one that runs. */
  ends?: "line" | "order" | "start" | "phone";
}

/** Before the end: the next demo has to wait for a machine again. */
export const Question = React.forwardRef<HTMLDialogElement, QuestionProps>(function Question({ onEnd, onGoOn, onClose }, ref) {
  const dialog = React.useRef<HTMLDialogElement>(null);
  React.useImperativeHandle(ref, () => dialog.current!, []);
  const title = React.useId();
  const { question } = useVoice();
  return (
    <dialog
      ref={dialog}
      onClose={onClose}
      aria-labelledby={title}
      className="m-auto max-w-sm rounded-lg border border-border bg-background p-6 text-foreground backdrop:bg-neutral-900/60"
    >
      <h2 id={title} className="text-lg font-semibold">
        {question.title}
      </h2>
      <p className="mt-2 text-muted-foreground">{question.text}</p>
      <div className="mt-6 flex gap-2">
        <Button
          onClick={() => {
            dialog.current!.close();
            onEnd();
          }}
        >
          {question.yes}
        </Button>
        <Button
          variant="secondary"
          onClick={() => {
            dialog.current!.close();
            onGoOn?.();
          }}
        >
          Keep going
        </Button>
      </div>
    </dialog>
  );
});
