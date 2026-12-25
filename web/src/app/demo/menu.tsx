"use client";

import * as React from "react";
import { ArrowLeft, Hand, Keyboard, Maximize, Move, Pointer, Power, RefreshCw, RotateCw, X, type LucideIcon } from "lucide-react";

import type { DemoState } from "@/lib/demo/protocol";
import type { Route } from "@/lib/demo/ways";
import { NOT_IN_THE_ANDROID_PHONE } from "@/lib/demo/words";
import { cn } from "@/lib/utils";

import { Countdown } from "./parts";

export interface MenuProps {
  app: string;
  state?: DemoState & { at: number };
  route: Route;
  android: boolean;
  two: boolean;
  keys: boolean;
  /** Not there where the browser gives no full screen, or already has. */
  onFull?(): void;
  onBack(): void;
  onTurn(): void;
  onType(): void;
  onRestart(): void;
  onMove(): void;
  onTwo(on: boolean): void;
  onKeys(on: boolean): void;
  onEnd(): void;
}

/** All that one can do with the phone beside touching it. A sheet from below, over the picture. */
export const Menu = React.forwardRef<HTMLDialogElement, MenuProps>(function Menu(props, ref) {
  const { app, state, route, android, two, keys } = props;
  const own = React.useRef<HTMLDialogElement>(null);
  React.useImperativeHandle(ref, () => own.current!);
  const title = React.useId();
  /** The sheet goes first: what is chosen may put the focus somewhere. */
  const then = (chosen: () => void) => () => {
    own.current!.close();
    chosen();
  };
  return (
    <dialog
      ref={own}
      aria-labelledby={title}
      // Beside the sheet is the dialog itself.
      onClick={(e) => e.target === e.currentTarget && own.current!.close()}
      className="mx-auto mb-0 mt-auto max-h-[88dvh] w-full max-w-md overflow-y-auto overscroll-contain rounded-t-2xl border border-b-0 border-border bg-background p-0 text-foreground backdrop:bg-neutral-900/50"
    >
      <div className="px-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] pt-3">
        <div className="flex items-start justify-between gap-3 pl-3">
          <div className="min-w-0 py-1">
            <h2 id={title} className="truncate text-lg font-semibold tracking-tight">
              {app}
            </h2>
            <p className="text-sm text-muted-foreground">
              {state?.left_seconds !== undefined && (
                <>
                  <Countdown from={state.left_seconds} at={state.at} /> left <span aria-hidden="true">·</span>{" "}
                </>
              )}
              <span className="sr-only">Connection: </span>
              {route === "direct" ? "direct" : "through iogrid"}
            </p>
          </div>
          <button type="button" aria-label="Close the menu" onClick={() => own.current!.close()} className={cn(press, "flex h-11 w-11 shrink-0 items-center justify-center")}>
            <X aria-hidden="true" className="h-5 w-5" />
          </button>
        </div>
        <div className="mt-1">
          {android && <Entry icon={ArrowLeft} name="Back" line="To the page before, in the app." onClick={then(props.onBack)} />}
          <Entry icon={RotateCw} name="Turn" line="Turns the simulated phone. Some apps stay as they are." onClick={then(props.onTurn)} />
          {props.onFull && <Entry icon={Maximize} name="Full screen" line="Hides the browser around the app." onClick={then(props.onFull)} />}
          <Entry icon={Keyboard} name="Use your own keyboard" line="For long texts, or your own language." onClick={then(props.onType)} />
          <Entry icon={RefreshCw} name="Start the app again" line="If the app hangs or has closed." onClick={then(props.onRestart)} />
          <Entry icon={Move} name="Move the menu button" line="To the other side. You can also drag it." onClick={then(props.onMove)} />
          <details className="group/more">
            <summary className={cn(press, "flex min-h-11 cursor-pointer list-none items-center px-3 text-sm text-muted-foreground underline underline-offset-4 [&::-webkit-details-marker]:hidden")}>
              Without a touch screen
            </summary>
            <Entry icon={Hand} name="Two fingers" line="One pointer is two fingers, to make things larger or smaller." on={two} onClick={then(() => props.onTwo(!two))} />
            <Entry
              icon={Pointer}
              name="Tap with keys"
              line="The arrow keys move a point, Enter taps, and Shift with an arrow key swipes."
              on={keys}
              onClick={then(() => props.onKeys(!keys))}
            />
          </details>
          <Entry icon={Power} name="End the demo" line="Deletes the machine, with everything in it." onClick={then(props.onEnd)} />
        </div>
        {android && <p className="px-3 pb-2 pt-1 text-sm text-muted-foreground">{NOT_IN_THE_ANDROID_PHONE}</p>}
      </div>
    </dialog>
  );
});

const press = "rounded-lg outline-none hover:bg-muted active:bg-muted focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring";

interface EntryProps {
  icon: LucideIcon;
  name: string;
  line: string;
  /** It stays on until it is pressed again. */
  on?: boolean;
  onClick(): void;
}

function Entry({ icon: Icon, name, line, on, onClick }: EntryProps) {
  const id = React.useId();
  return (
    <button type="button" aria-label={name} aria-describedby={id} aria-pressed={on} onClick={onClick} className={cn(press, "flex min-h-14 w-full items-center gap-4 px-3 py-2 text-left")}>
      <Icon aria-hidden="true" className="h-5 w-5 shrink-0" />
      <span className="min-w-0">
        <span className="block font-medium">
          {name}
          {on && <span className="text-primary"> (on)</span>}
        </span>
        <span id={id} className="block text-sm text-muted-foreground">
          {line}
        </span>
      </span>
    </button>
  );
}
