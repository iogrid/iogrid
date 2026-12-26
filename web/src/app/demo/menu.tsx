"use client";

import * as React from "react";
import { ArrowLeft, ClipboardPaste, Hand, House, Keyboard, Link, Maximize, Move, Pointer, RefreshCw, RotateCw, type LucideIcon } from "lucide-react";

import { isPhone } from "@/lib/demo/calls";
import { isOwnWindow } from "@/lib/demo/own-window";
import type { DemoState, PhoneButton } from "@/lib/demo/protocol";
import { useVoice } from "@/lib/demo/voice";
import type { Route } from "@/lib/demo/ways";
import { FORGOTTEN_LOCK, NOT_IN_THE_ANDROID_PHONE } from "@/lib/demo/words";
import { cn } from "@/lib/utils";

import { End, Status } from "./parts";
import { press, Sheet } from "./sheet";

export interface MenuProps {
  app: string;
  state?: DemoState & { at: number };
  route: Route;
  android: boolean;
  /** Those of the phone itself. */
  buttons: readonly PhoneButton[];
  /** The phone cannot be reached. */
  locked: boolean;
  two: boolean;
  keys: boolean;
  /** Not there where the browser gives no full screen, or already has. */
  onFull?(): void;
  onButton(name: PhoneButton): void;
  onTurn(): void;
  onType(): void;
  onPaste(): void;
  /** Not there where the phone has a home screen. */
  onRestart?(): void;
  /** It has several apps, and a link is for one of them. */
  whole: boolean;
  /** It opens web pages, too. */
  pages: boolean;
  onLink(): void;
  onMove(): void;
  onTwo(on: boolean): void;
  onKeys(on: boolean): void;
  onEnd(): void;
}

const ON_THE_PHONE: Record<PhoneButton, { icon: LucideIcon; name: string; line: string }> = {
  home: { icon: House, name: "Home", line: "To the home screen, with all its apps." },
  back: { icon: ArrowLeft, name: "Back", line: "To the page before, in the app." },
};

/** All that one can do with the phone beside touching it. A sheet from below, over the picture. */
export const Menu = React.forwardRef<HTMLDialogElement, MenuProps>(function Menu(props, ref) {
  const { app, state, route, android, locked, two, keys } = props;
  const { untilWhen, used } = useVoice();
  const own = React.useRef<HTMLDialogElement>(null);
  React.useImperativeHandle(ref, () => own.current!, []);
  /** The sheet goes first: what is chosen may put the focus somewhere. */
  const then = (chosen: () => void) => () => {
    own.current!.close();
    chosen();
  };
  const phone = isPhone();
  // A computer has a keyboard and room for the button: there these two are for few.
  const type = (
    <Entry
      icon={Keyboard}
      name={phone ? "Use your own keyboard" : "Use a text field"}
      line={phone ? "For long texts, or your own language." : "For long texts, or languages such as Chinese."}
      onClick={then(props.onType)}
    />
  );
  const move = <Entry icon={Move} name="Move the menu button" line="To the other side. You can also drag it." onClick={then(props.onMove)} />;
  return (
    <Sheet
      ref={own}
      title={app}
      under={<Status route={route} />}
      close="Close the menu"
      foot={
        <>
          {used}
          <End className="w-full" onEnd={then(props.onEnd)} />
          <p className="mt-2 text-sm text-muted-foreground">{untilWhen(state, isOwnWindow() ? "window" : "page")}</p>
        </>
      }
    >
      <div className="mt-1">
        {props.buttons.map((b) => (
          <Entry key={b} {...ON_THE_PHONE[b]} off={locked} onClick={then(() => props.onButton(b))} />
        ))}
        <Entry icon={RotateCw} name="Turn" line="Turns the simulated phone. Some apps stay as they are." off={locked} onClick={then(props.onTurn)} />
        {props.onFull && <Entry icon={Maximize} name="Full screen" line="Hides the browser around the app." onClick={then(props.onFull)} />}
        {phone && type}
        <Entry icon={ClipboardPaste} name="Paste text" line="Types what you have copied on this device. Tap a text field in the app first." off={locked} onClick={then(props.onPaste)} />
        {props.onRestart && <Entry icon={RefreshCw} name="Start the app again" line="If the app hangs or has closed." off={locked} onClick={then(props.onRestart)} />}
        <Entry
          icon={Link}
          name={props.whole ? "Open a link" : "Open a link in the app"}
          line={props.pages ? "A web page, or a link of one of your apps." : "For apps with links of their own, to sign in, pay or connect."}
          off={locked}
          onClick={then(props.onLink)}
        />
        {phone && move}
        <details className="group/more">
          <summary className={cn(press, "flex min-h-11 cursor-pointer list-none items-center px-3 text-sm text-muted-foreground underline underline-offset-4 [&::-webkit-details-marker]:hidden")}>
            {phone ? "Without a touch screen" : "More"}
          </summary>
          {!phone && (
            <p className="px-3 pb-2 text-sm text-muted-foreground">
              Click to tap. Hold and drag to swipe. Your keyboard types into the app, and the Tab key leaves the screen.
            </p>
          )}
          {!phone && type}
          <Entry icon={Hand} name="Two fingers" line={`One pointer is two fingers, to make things larger or smaller.${phone ? "" : " Or hold Alt (Option on a Mac)."}`} on={two} onClick={then(() => props.onTwo(!two))} />
          <Entry
            icon={Pointer}
            name="Tap with keys"
            line="The arrow keys move a point, Enter taps, and Shift with an arrow key swipes."
            on={keys}
            onClick={then(() => props.onKeys(!keys))}
          />
          {!phone && move}
        </details>
      </div>
      {android && <p className="px-3 pb-3 pt-1 text-sm text-muted-foreground">{NOT_IN_THE_ANDROID_PHONE}</p>}
      {android && props.whole && <p className="px-3 pb-3 pt-1 text-sm text-muted-foreground">{FORGOTTEN_LOCK}</p>}
    </Sheet>
  );
});

interface EntryProps {
  icon: LucideIcon;
  name: string;
  line: string;
  /** It stays on until it is pressed again. */
  on?: boolean;
  /** Not now. */
  off?: boolean;
  onClick(): void;
}

function Entry({ icon: Icon, name, line, on, off, onClick }: EntryProps) {
  const id = React.useId();
  return (
    <div className="relative flex min-h-14 items-center gap-4 rounded-lg px-3 py-2 hover:bg-muted active:bg-muted has-[:disabled]:pointer-events-none has-[:disabled]:opacity-50 has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-inset has-[:focus-visible]:ring-ring">
      <Icon aria-hidden="true" className="h-5 w-5 shrink-0" />
      <div className="min-w-0">
        {/* Only the name is the button's own text, and all of the row presses it. */}
        <button type="button" disabled={off} aria-describedby={id} aria-pressed={on} onClick={onClick} className="block text-left font-medium outline-none after:absolute after:inset-0">
          {name}
          {on && (
            <span aria-hidden="true" className="text-primary">
              {" "}
              (on)
            </span>
          )}
        </button>
        <p id={id} className="text-sm text-muted-foreground">
          {line}
        </p>
      </div>
    </div>
  );
}
