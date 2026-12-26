import * as React from "react";

import type { Words } from "./words";

/**
 * On a computer the phone has a window of its own: in the phone's shape, as high as the screen
 * allows, with nothing in it but the phone.
 *
 * The browser gives such a window a copy of what the tab knows (calls.ts) in the moment it opens
 * it. That is how the reference of the link gets there: it is in no address, no title, no history
 * and no name. After that the two only talk over a channel that no other website can hear.
 */

/** The start of its name, which stays with it when it is loaded again. The rest is random. */
const NAMED = "iogrid-phone-";
export const isOwnWindow = () => window.name.startsWith(NAMED);

/** Behind it `?window` lets our server draw the phone at once, not first the website. It says nothing else. */
const ADDRESS = "/demo?window";

/** The shape of an iPhone. The window takes the right one as soon as the machine has said it. */
const USUAL = 402 / 874;

interface Size {
  width: number;
  height: number;
}

/** The largest picture of this shape in this room. */
function largest(room: Size, shape: number): Size {
  const height = Math.floor(Math.min(room.height, room.width / shape));
  return { width: Math.round(height * shape), height };
}

/** Where windows may be: without the bars of the system. `availLeft` and `availTop` are for whoever has two screens. */
function desk() {
  const { availWidth: width, availHeight: height, availLeft: left = 0, availTop: top = 0 } = window.screen as Screen & {
    availLeft?: number;
    availTop?: number;
  };
  return { width, height, left, top };
}

/**
 * A window in the shape of a phone, only in the click itself, or no browser allows it. Without an
 * address it is the one that has this name already, as it is, or a new and empty one.
 */
export function phoneWindow(address: string, name: string): Window | null {
  const { width, height, left, top } = desk();
  const size = largest({ width, height }, USUAL);
  const own = window.open(
    address,
    name,
    `popup,width=${size.width},height=${size.height},left=${left + Math.round((width - size.width) / 2)},top=${top}`,
  );
  if (!own || own.closed) return null;
  own.opener = null; // it has no way back into this page
  return own;
}

/**
 * It returns the name of the window, and nothing where the browser opens none, or a tab instead:
 * that has not the shape of a phone.
 */
export function openOwn(): string | undefined {
  if (typeof BroadcastChannel === "undefined") return undefined;
  const name = NAMED + crypto.randomUUID();
  const own = phoneWindow(ADDRESS, name);
  if (!own) return undefined;
  if (own.menubar.visible) {
    own.close();
    return undefined;
  }
  return name;
}

/**
 * In the window: gives it the shape of the phone, as large as the screen allows. A phone that was
 * turned stays as large as it was, as it would in his hand. Where the browser does not let a page
 * do that, the phone is whole all the same, with black beside it.
 */
export function fit(shape = USUAL, turned = false): void {
  const bars = { width: window.outerWidth - window.innerWidth, height: window.outerHeight - window.innerHeight };
  const screen = desk();
  const room = { width: screen.width - bars.width, height: screen.height - bars.height };
  if (turned) {
    const now = largest({ width: window.innerWidth, height: window.innerHeight }, 1 / shape);
    const long = Math.max(now.width, now.height);
    room.width = Math.min(room.width, long);
    room.height = Math.min(room.height, long);
  }
  const size = largest(room, shape);
  const [width, height] = [size.width + bars.width, size.height + bars.height];
  if (Math.abs(width - window.outerWidth) < 2 && Math.abs(height - window.outerHeight) < 2) return;
  // Its middle stays where it is, as far as the whole window is on the screen then.
  const within = (at: number, from: number, space: number) => Math.round(Math.max(from, Math.min(at, from + space)));
  const left = within(window.screenX + (window.outerWidth - width) / 2, screen.left, screen.width - width);
  const top = within(window.screenY + (window.outerHeight - height) / 2, screen.top, screen.height - height);
  window.resizeTo(width, height);
  window.moveTo(left, top);
}

/** Brings the window to the front, only in a click. False: there is none any more. */
export function front(name: string): boolean {
  const own = window.open("", name); // an empty address: it is not loaded again
  if (!own) return true; // the browser says no, and the channel says whether it is there
  let empty = false;
  try {
    empty = own.location.href === "about:blank";
  } catch {
    // It has gone to another website.
  }
  if (empty) own.close(); // that is a new one: the phone's is gone
  else own.focus();
  return !empty;
}

/** How the window stands. */
export interface Here {
  at: "open" | "over";
  /** With these the page can open the demo again, after the window was closed. */
  id?: string;
  key?: string;
  /** The phone goes on when this window is closed. Not there before our service has told about the demo. */
  stays?: boolean;
  /** What its title says. */
  says?: string;
  /** What he has to know now, wherever he looks. */
  note?: string;
  /** He has pressed "End", and it is not over yet. When this window is closed the page goes on with that. */
  ending?: true;
  /** Why it is over. */
  words?: Words;
  /** He has ended it himself, so the window is not needed any more. */
  mine?: boolean;
}

type Said = { t: "there" } | { t: "end" } | { t: "close" } | { t: "here"; here: Here };

/** From the page to the window. */
export function sayTo(name: string, t: "end" | "close"): void {
  const line = new BroadcastChannel(name);
  line.postMessage({ t } satisfies Said);
  line.close();
}

/** In the window: says how it stands when that changes, and when the page asks. Nothing before it knows that itself. */
export function useHere(here: Here | undefined, onEnd: () => void): void {
  const now = here && JSON.stringify(here);
  React.useEffect(() => {
    if (!now || !isOwnWindow()) return;
    const line = new BroadcastChannel(window.name);
    const say = () => line.postMessage({ t: "here", here: JSON.parse(now) as Here } satisfies Said);
    line.onmessage = ({ data }: MessageEvent<Said>) => {
      if (data.t === "there") say();
      if (data.t === "end") onEnd();
      if (data.t === "close") window.close();
    };
    say();
    return () => line.close();
  }, [now, onEnd]);
}

const ASKS_EVERY = 1000;
/** So many questions without an answer, and the window is gone: closed, or its browser has ended. */
const GONE_AFTER = 2;
/** A new one has to be loaded first. One that was there before answers at once. */
const LOADED_WITHIN = 10;

/**
 * In the page: hears how the window stands, and with `undefined` that it is gone. It asks, because
 * a window that is closed does not always get to say so, and one that is loaded again comes back.
 */
export function follow(name: string, isNew: boolean, hear: (here?: Here) => void): () => void {
  const line = new BroadcastChannel(name);
  let [unanswered, most] = [0, isNew ? LOADED_WITHIN : 1];
  const ask = () => {
    if (unanswered === most) hear(undefined);
    unanswered += 1;
    line.postMessage({ t: "there" } satisfies Said);
  };
  line.onmessage = ({ data }: MessageEvent<Said>) => {
    if (data.t !== "here") return;
    [unanswered, most] = [0, GONE_AFTER];
    hear(data.here);
  };
  ask();
  const asks = setInterval(ask, ASKS_EVERY);
  return () => {
    clearInterval(asks);
    line.close();
  };
}
