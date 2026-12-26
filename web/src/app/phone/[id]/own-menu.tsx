"use client";

import * as React from "react";

import { short } from "@/design";
import { isPhone } from "@/lib/demo/calls";
import { isOwnWindow } from "@/lib/demo/own-window";
import type { DemoState, PhoneButton } from "@/lib/demo/protocol";
import { useVoice } from "@/lib/demo/voice";
import type { Route } from "@/lib/demo/ways";
import { FORGOTTEN_LOCK, NOT_IN_THE_ANDROID_PHONE } from "@/lib/demo/words";
import { billingOf } from "@/lib/phones";

import { aboutIt, useMine } from "./frame";
import type { Cost } from "./use-cost";

export interface OwnMenuProps {
  name: string;
  state?: DemoState & { at: number };
  route: Route;
  cost?: Cost;
  android: boolean;
  /** Those of the phone itself. */
  buttons: readonly PhoneButton[];
  /** The phone cannot be reached. */
  locked: boolean;
  two: boolean;
  keys: boolean;
  /** It has a home screen, and as many apps as he puts on it. */
  whole: boolean;
  pages: boolean;
  /** What stands beside the phone already is not in the menu a second time. */
  beside: boolean;
  /** Not there where the browser gives no full screen, or already has. */
  onFull?(): void;
  onButton(name: PhoneButton): void;
  onTurn(): void;
  onType(): void;
  onPaste(): void;
  /** Not there where the phone has a home screen. */
  onRestart?(): void;
  onLink(): void;
  /** Not there where no button lies on the picture. */
  onMove?(): void;
  onTwo(): void;
  onKeys(): void;
  onEnd(): void;
}

export const BUTTON: Record<PhoneButton, { name: string; line: string }> = {
  home: { name: "All its apps", line: "To its home screen." },
  back: { name: "Back", line: "To the page before, in the app." },
};

/** Brings one more app, on the page about this phone: that opens beside it. */
export function BringAnApp({ children }: { children?: React.ReactNode }) {
  const mine = useMine();
  return (
    <a href={aboutIt(mine, true)} target="_blank" rel="noopener">
      <span>Bring an app{children}</span>
    </a>
  );
}

/** What it has cost, and what is left. */
export function Money({ cost, children }: { cost?: Cost; children?: React.ReactNode }) {
  if (!cost) return null;
  const { used, free, left, enough } = cost;
  return (
    <>
      {used === undefined ? null : (
        <b>
          {short(used)} GRID so far{free ? ", on your own Mac" : ""}
        </b>
      )}
      {left === undefined ? null : (
        <span className="soft small block">
          {left} GRID left{enough ? `, ${enough}` : ""}
        </span>
      )}
      {children}
    </>
  );
}

/** All that one can do with the phone beside touching it. A sheet over the picture. */
export const OwnMenu = React.forwardRef<HTMLDialogElement, OwnMenuProps>(function OwnMenu(props, ref) {
  const { name, state, route, cost, android, locked, two, keys, whole, beside } = props;
  const { untilWhen, end } = useVoice();
  const { workspace, phone: mine } = useMine();
  const own = React.useRef<HTMLDialogElement>(null);
  React.useImperativeHandle(ref, () => own.current!, []);
  const id = React.useId();
  /** The sheet goes first: what is chosen may put the focus somewhere. */
  const then = (chosen: () => void) => () => {
    own.current!.close();
    chosen();
  };
  const phone = isPhone();
  // A computer has a keyboard and room for the button: there these two are for few.
  const type = (
    <Entry
      name={phone ? "Use your own keyboard" : "Use a text field"}
      line={phone ? "For long texts, or your own language." : "For long texts, or languages such as Chinese."}
      onClick={then(props.onType)}
    />
  );
  const move = props.onMove ? <Entry name="Move the menu button" line="To the other side. You can also drag it." onClick={then(props.onMove)} /> : null;
  return (
    <dialog ref={own} aria-labelledby={id} className="sheet menu" onClick={(e) => e.target === e.currentTarget && own.current!.close()}>
      <div className="row between">
        <h2 id={id} className="min-w-0 flex-1 truncate">
          {beside ? "More" : name}
        </h2>
        <button type="button" className="xx" aria-label="Close the menu" onClick={() => own.current!.close()}>
          <Cross />
        </button>
      </div>
      {beside ? null : (
        <div className="have1" data-testid="used">
          <p>
            <Money cost={cost} />
          </p>
          {cost?.left === undefined || cost.free ? null : (
            <a className="txt" href={billingOf(workspace)} target="_blank" rel="noopener">
              Buy GRID
            </a>
          )}
        </div>
      )}
      <ul className="quiet">
        {beside ? null : (
          <>
            {props.buttons.map((b) => (
              <Entry key={b} {...BUTTON[b]} off={locked} onClick={then(() => props.onButton(b))} />
            ))}
            {whole && mine?.stays ? (
              <li>
                <BringAnApp>
                  <small>It is on the phone the next time you open it.</small>
                </BringAnApp>
              </li>
            ) : null}
            <Entry name="Turn it" line="Some apps stay as they are." off={locked} onClick={then(props.onTurn)} />
          </>
        )}
        {props.onFull ? <Entry name="Full screen" line="Hides the browser around the phone." onClick={then(props.onFull)} /> : null}
        {phone ? type : null}
        <Entry name="Paste text" line="Types what you have copied on this device. Tap a text field in the app first." off={locked} onClick={then(props.onPaste)} />
        {props.onRestart ? <Entry name="Start the app again" line="If the app hangs or has closed." off={locked} onClick={then(props.onRestart)} /> : null}
        <Entry name="Open a link" line={props.pages ? "A web page, or a link of one of your apps." : "For apps with links of their own, to sign in, pay or connect."} off={locked} onClick={then(props.onLink)} />
        {phone ? move : null}
      </ul>
      <details>
        <summary>{phone ? "Without a touch screen" : "Mouse and keys"}</summary>
        <div>
          {phone ? null : <p className="small">Click to tap. Hold and drag to swipe. Your keyboard types on the phone, and the Tab key leaves it.</p>}
          <ul className="quiet">
            {phone ? null : type}
            <Entry name="Two fingers" line={`One pointer is two fingers, to make things larger or smaller.${phone ? "" : " Or hold Alt (Option on a Mac)."}`} on={two} onClick={then(props.onTwo)} />
            <Entry name="Tap with keys" line="The arrow keys move a point, Enter taps, and Shift with an arrow key swipes." on={keys} onClick={then(props.onKeys)} />
            {phone ? null : move}
          </ul>
        </div>
      </details>
      {android ? (
        <div className="small soft mt-4 grid gap-3">
          <p>{NOT_IN_THE_ANDROID_PHONE}</p>
          {whole ? <p>{FORGOTTEN_LOCK}</p> : null}
        </div>
      ) : null}
      <p className="small soft mt-4">
        <span className="vh">Connection: </span>
        {route === "direct" ? "The picture comes straight from its Mac." : "The picture comes through ioGrid."}
      </p>
      {beside ? null : (
        <div className="foot1">
          <button type="button" className="btn wide" onClick={then(props.onEnd)}>
            {end}
          </button>
          <p className="small soft">{untilWhen(state, isOwnWindow() ? "window" : "page")}</p>
        </div>
      )}
    </dialog>
  );
});

export const Cross = () => (
  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.6" strokeLinecap="round" aria-hidden="true">
    <path d="M5 5l14 14M19 5L5 19" />
  </svg>
);

interface EntryProps {
  name: string;
  line?: string;
  /** It stays on until it is pressed again. */
  on?: boolean;
  /** Not now. */
  off?: boolean;
  onClick(): void;
}

export function Entry({ name, line, on, off, onClick }: EntryProps) {
  const id = React.useId();
  return (
    <li>
      {/* Only its name is the name of the button. The line below says more of it. */}
      <button type="button" disabled={off} aria-pressed={on} aria-labelledby={`${id}n`} aria-describedby={line ? `${id}l` : undefined} onClick={onClick}>
        <span className={line ? "ent" : undefined}>
          <span id={`${id}n`}>{name}</span>
          {on ? <span aria-hidden="true"> (on)</span> : null}
          {line ? <small id={`${id}l`}>{line}</small> : null}
        </span>
      </button>
    </li>
  );
}
