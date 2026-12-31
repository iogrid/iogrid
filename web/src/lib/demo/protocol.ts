/**
 * The messages of a demo in the browser, as the page sees them
 * (docs/contracts/demo-v1). demo-gateway has checked what comes from the device; still,
 * nothing from outside is used here before its type is known.
 */
import { platformOf } from "@/lib/platform";

export const PROTOCOL = "iogrid-demo.v1";

/** What a close code of demo-gateway means. All others: connect again. */
export const CLOSE = { over: 1000, unknown: 4401, replaced: 4409 } as const;

/** Where a demo stands. */
export interface DemoState {
  state: "waiting" | "starting" | "running" | "ended";
  app: string;
  /** For which phone the app is. Read it with `platformOf`. */
  platform?: string;
  reason?: string;
  /** So long without a touch, and a demo ends. Once it is his turn. */
  idle_seconds?: number;
  /** His place among the visitors. */
  place?: number;
  /** It is his turn, and he waits for a Mac. */
  machine?: boolean;
  /** How many builds go before him. Not there: nobody knows. */
  builds_before?: number;
  /** No computer that is connected can run it, so it is no line. */
  none_can?: boolean;
  /** What kind of computer could: "a Mac with macOS 26 or newer". Not there: none of that kind was here lately. */
  could_run?: string;
  /** Its owner gets a mail when it begins. */
  tells?: boolean;
  waited_seconds: number;
  /** So long a start can take, once a Mac works for him. Until the first picture. */
  start_up_to_seconds?: number;
  /** So long the page may be away while he waits, and his place is kept. Without it the phone goes on without the page. */
  away_seconds?: number;
}

export interface Hello {
  t: "hello";
  width: number;
  height: number;
  /** So many pixels are one point. */
  scale?: number;
  codec: string;
  device: string;
  /** Read it with `platformOf`. */
  platform?: string;
  /** Only the phone of its owner has it: a whole phone with a home screen, and these are its buttons. */
  buttons?: string[];
  /** A link may be the address of a web page: this phone has its own browser. */
  browser?: boolean;
}

/** The buttons of a phone that this page can show. */
export const BUTTONS = ["home", "back"] as const;
export type PhoneButton = (typeof BUTTONS)[number];

export type FromServer =
  | ({ t: "demo" } & DemoState)
  | { t: "warning"; reason: string; seconds: number }
  | Hello
  | { t: "state"; state: string } // of the device, or of the relay about it: see isCut
  | { t: "keyboard"; shown: boolean }
  | Linked
  | { t: "line"; paces?: boolean } // the relay has read ours. `paces`: it sees itself what this line carries
  | Ways
  | Offer
  | Candidate
  | Way;

const LINKED = ["opened", "not_of_this_app", "failed"] as const;
/** What became of the link with this number. */
export type Linked = { t: "link"; id: number; is: (typeof LINKED)[number] };

/** Whether the page may try to reach the device directly, and with which STUN servers (host:port). */
export type Ways = { t: "ways"; direct: false } | { t: "ways"; direct: true; stun: string[] };

/** What is new in the description of each connection. The rest of it each side writes itself. */
export interface End {
  ufrag: string;
  pwd: string;
  fingerprint: string;
}

/** The device's end of a try. `goes_on`: with the connection that this try has made, over another way. */
export type Offer = { t: "offer"; try: number; goes_on?: number } & End;

/** Where one side may be reached. */
export interface Candidate {
  t: "candidate";
  try: number;
  ip: string;
  port: number;
}

/** Which way is in use from now on. */
export interface Way {
  t: "way";
  try: number;
  way: "direct" | "relay";
}

export type Phase = "down" | "move" | "up";

/** What the visitor does. `n` counts it while a direct way is tried or in use: it goes over both ways then. */
export type Does = (
  | { t: "touch"; phase: Phase; x: number; y: number; id: 0 | 1 }
  | { t: "text"; text: string }
  | { t: "key"; key: string }
  | { t: "button"; name: PhoneButton }
  | { t: "rotate"; to: "portrait" | "landscape" }
  | { t: "restart" }
  | { t: "link"; id: number; link: string }
) & { n?: number };

export type ToServer =
  | { t: "view"; key: string }
  | Does
  | { t: "direct"; try: number; goes_on?: number }
  | ({ t: "answer"; try: number } & End)
  | Candidate
  | Way
  | { t: "zone"; name: string }
  | { t: "quality"; kbps: number }
  | { t: "codec"; want: "h264" | "jpeg" }
  | { t: "keyframe" }
  | { t: "line" }
  | { t: "stay" }
  | { t: "end" };

type Fields = Record<string, unknown>;
const text = (v: unknown): v is string => typeof v === "string";
const number = (v: unknown): v is number => typeof v === "number" && Number.isFinite(v);

const known: Record<string, (m: Fields) => boolean> = {
  demo: isDemoState,
  warning: (m) => text(m.reason) && number(m.seconds),
  hello: (m) => number(m.width) && number(m.height) && m.width > 0 && m.height > 0 && text(m.codec) && text(m.device) && platformOf(m) !== undefined && (m.buttons === undefined || (Array.isArray(m.buttons) && m.buttons.every(text))) && (m.browser === undefined || typeof m.browser === "boolean"),
  state: (m) => text(m.state),
  keyboard: (m) => typeof m.shown === "boolean",
  link: (m) => number(m.id) && (LINKED as readonly unknown[]).includes(m.is),
  line: () => true,
  ways: (m) => m.direct === false || (m.direct === true && Array.isArray(m.stun) && m.stun.every(text)),
  offer: (m) => number(m.try) && (m.goes_on === undefined || number(m.goes_on)) && text(m.ufrag) && text(m.pwd) && text(m.fingerprint),
  candidate: (m) => number(m.try) && text(m.ip) && number(m.port),
  way: (m) => number(m.try) && (m.way === "direct" || m.way === "relay"),
};

export function isDemoState(m: Fields): boolean {
  return text(m.state) && text(m.app) && number(m.waited_seconds);
}

/** Reads a short message. null: one that this page does not know. */
export function readMessage(raw: string): FromServer | null {
  let m: unknown;
  try {
    m = JSON.parse(raw);
  } catch {
    return null;
  }
  if (typeof m !== "object" || m === null) return null;
  const { t } = m as Fields;
  return text(t) && Object.hasOwn(known, t) && known[t]!(m as Fields) ? (m as FromServer) : null;
}

export interface Picture {
  jpeg: boolean;
  /** It can be shown without the ones before it. */
  key: boolean;
  number: number;
  /** In microseconds. */
  time: number;
  data: Uint8Array;
}

const HEAD = 16;

/** Reads a binary message. null: one that this page does not know. */
export function readPicture(raw: ArrayBuffer): Picture | null {
  if (raw.byteLength <= HEAD) return null;
  const head = new DataView(raw, 0, HEAD);
  const kind = head.getUint8(0);
  if (kind !== 1 && kind !== 2) return null;
  return {
    jpeg: kind === 2,
    key: kind === 2 || (head.getUint8(1) & 1) === 1,
    number: head.getUint32(4),
    time: Number(head.getBigUint64(8)),
    data: new Uint8Array(raw, HEAD),
  };
}

/** So much of a text goes into one message: it holds up to 4 KiB, whatever the letters are. */
const LETTERS = 250;

/** A text as messages, however long it is. */
export function textMessages(all: string): ToServer[] {
  const letters = Array.from(all.replace(/\r\n?/g, "\n"));
  const messages: ToServer[] = [];
  for (let i = 0; i < letters.length; i += LETTERS) {
    messages.push({ t: "text", text: letters.slice(i, i + LETTERS).join("") });
  }
  return messages;
}

const KEYS: Record<string, string> = {
  Enter: "enter",
  Backspace: "delete",
  Escape: "escape",
  ArrowUp: "arrow-up",
  ArrowDown: "arrow-down",
  ArrowLeft: "arrow-left",
  ArrowRight: "arrow-right",
};

/**
 * What a key does in the app. Nothing for Tab, which goes on to the next part of the page
 * as everywhere (WCAG 2.1.2), and for what belongs to the browser.
 */
export function keyMessage(
  e: Pick<KeyboardEvent, "key" | "altKey" | "ctrlKey" | "metaKey" | "isComposing"> & { getModifierState?(k: string): boolean },
): ToServer | null {
  // The right Alt key of many keyboards also says that Ctrl is down.
  if (e.isComposing || e.metaKey || (e.ctrlKey && !e.getModifierState?.("AltGraph"))) return null;
  // With Alt they belong to the browser: Alt and the left arrow go back.
  if (Object.hasOwn(KEYS, e.key)) return e.altKey ? null : { t: "key", key: KEYS[e.key]! };
  // The names of keys are Latin words. One key of an Arabic keyboard gives two letters.
  return Array.from(e.key).length === 1 || /[^ -~]/.test(e.key) ? { t: "text", text: e.key } : null;
}

/**
 * The browser is still putting this letter together, as for Chinese and Japanese: it gives the
 * result to a text field alone, and none to the picture of a phone.
 */
export const isLost = (e: Pick<KeyboardEvent, "key" | "isComposing">): boolean =>
  e.isComposing || e.key === "Process";

const letters = new Intl.Segmenter(undefined, { granularity: "grapheme" });

/**
 * What one "delete" takes away in iOS: a whole letter, also a flag or a hand with a colour,
 * which are several characters. But in Hebrew, Arabic, Hindi, Thai and all others from
 * U+0530 to U+194F each mark is taken alone (CoreFoundation, CFString.c, "backward deletion").
 */
const split = (s: string) =>
  Array.from(letters.segment(s), (l) => l.segment.split(/(?=[\u0530-\u10ff\u1200-\u194f])/)).flat();

/**
 * What has to be typed so that a text field that had `before` has `after`. Phones do not
 * tell which key was pressed, and put in whole words, so this is what works everywhere.
 */
export function typed(before: string, after: string): ToServer[] {
  const a = split(before);
  const b = split(after);
  let same = 0;
  while (same < a.length && same < b.length && a[same] === b[same]) same++;
  return [
    ...a.slice(same).map((): ToServer => ({ t: "key", key: "delete" })),
    ...textMessages(b.slice(same).join("")),
  ];
}

/** The relay has lost the machine for the moment, or for longer: nothing that the visitor does gets to the phone. */
export const isCut = (device?: string): boolean => device === "reconnecting" || device === "away";
