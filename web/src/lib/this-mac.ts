import { MAC_NEEDS } from "@/content/products";

/**
 * A Mac that joins without the Terminal (docs/adr/0011-a-mac-joins-without-the-terminal.md).
 * The program on it has opened /connect with this behind the "#": a secret, and what the Mac
 * is. A server never sees either. No DOM here but the storage of the browser.
 */
export interface ThisMac {
  /** Only the Mac that made it knows it. Without it nobody is let in there. */
  secret: string;
  name: string;
  appleChip: boolean;
  macos: number;
  memory: number;
  processors: number;
  /** Free space in GB, if the Mac could tell. */
  free: number | null;
  /** Whether it has an Xcode with which it can make its image itself. */
  xcode: boolean;
  /** "own": its owner has set another way himself, and no page changes that. */
  iphone: "on" | "off" | "own";
  android: "on" | "off";
  /** Whether the owner's own iPhone may go out through it. Not there: a program of before, which knows nothing of it. */
  own?: "on" | "off";
  /** Whether it stays awake on its charger when it takes builds. Not there: a program up to 0.1.19, which cannot be told here. */
  awake?: "on" | "off";
  /** Whether people at our VPN go out through it. Not there: a program of before, which knows nothing of it. */
  share?: "on" | "off";
  /** They did until 0.1.24, where nobody read what it means. That counts no more, and the owner has not chosen since. */
  shareAgain?: boolean;
  /** How fast they are at most, in Mbit/s, and how much they use in a month, in GB. */
  mbits?: number;
  gb?: number;
  /** Its program runs Android phones on a Mac that is too small for all else. One until 0.1.8 does not say it. */
  onlyPhones: boolean;
  /** Its id, if it is in an account already. */
  machine: string | null;
}

/**
 * A computer with another system (docs/contracts/earn-computer-v1.md). The page only connects it: what it does for
 * others is switched in the application on it.
 */
export interface ThisComputer {
  secret: string;
  name: string;
  system: "linux" | "windows";
  /** Whether its owner has switched on the programs of customers there. */
  programs: boolean;
  machine: string | null;
}

/** What stands behind the "#" of an address, and what all computers say there. null: it is not from the program. */
function readPart(hash: string) {
  const part = new URLSearchParams(hash.replace(/^#/, ""));
  const text = (name: string) => part.get(name) ?? "";
  if (text("v") !== "1" || !/^[0-9a-f]{64}$/.test(text("s"))) return null;
  return {
    text,
    number: (name: string) => (/^\d{1,6}$/.test(text(name)) ? Number(text(name)) : null),
    one: <T extends string>(name: string, ...of: T[]) => of.find((v) => v === text(name)),
    secret: text("s"),
    // Somebody else may have made the link: his words are never more than a name. A computer may have none.
    name: text("name").replace(/[\p{C}\p{Z}\s]+/gu, " ").trim().slice(0, 64),
    machine: /^[0-9a-f-]{36}$/.test(text("machine")) ? text("machine") : null,
  };
}

export function readThisComputer(hash: string): ThisComputer | null {
  const part = readPart(hash);
  const system = part?.one("system", "linux", "windows");
  if (!part || !system) return null;
  return { secret: part.secret, name: part.name || "Computer", system, programs: part.text("programs") === "on", machine: part.machine };
}

export function readThisMac(hash: string): ThisMac | null {
  const part = readPart(hash);
  if (!part) return null;
  const { text, number, one } = part;
  const macos = number("macos");
  const memory = number("memory");
  const processors = number("cpus");
  const iphone = one("iphone", "on", "off", "own");
  const android = one("android", "on", "off");
  if (macos === null || memory === null || processors === null || !iphone || !android) return null;
  return {
    secret: part.secret,
    name: part.name || "Mac",
    appleChip: text("apple") === "1",
    macos,
    memory,
    processors,
    free: number("free"),
    xcode: text("xcode") === "1",
    iphone,
    android,
    own: one("own", "on", "off"),
    awake: one("awake", "on", "off"),
    share: one("share", "on", "off"),
    shareAgain: text("again") === "share" || undefined,
    mbits: number("mbits") ?? undefined,
    gb: number("gb") ?? undefined,
    onlyPhones: text("only") === "phones",
    machine: part.machine,
  };
}

/**
 * Whether this browser runs on a Mac. On another device the way over 127.0.0.1 leads to whatever
 * listens there, so nobody gets a token. An iPad says that it is a Mac, but no Mac has a touch
 * screen.
 */
export const onAMac = () => /^Mac/.test(navigator.platform) && !(navigator.maxTouchPoints > 1);

/** The same for the others. An Android phone says "Linux" too, and a laptop with Linux can have a touch screen. */
export const onA = (system: ThisComputer["system"]) =>
  system === "windows" ? /^Win/.test(navigator.platform) : /^Linux/.test(navigator.platform) && !/Android/.test(navigator.userAgent);

/** What this Mac lacks for all of it, or null. The program has the same limits. */
export function whatItLacks(mac: ThisMac): string | null {
  const { macos, phones, processors } = MAC_NEEDS;
  if (!mac.appleChip) return "an Apple chip, and this Mac has none";
  if (mac.memory < phones.memory) return `${phones.memory} GB of memory, and this Mac has ${mac.memory}`;
  if (mac.macos < macos) return `macOS ${macos} or newer, and this Mac has ${mac.macos}`;
  if (mac.processors < processors) return `${processors} processors, and this Mac has ${mac.processors}`;
  return null;
}

/** Whether it runs Android phones and nothing else. */
export const isSmall = (mac: ThisMac) => mac.memory < MAC_NEEDS.memory && !whatItLacks(mac);

/** What the owner lets it do. */
export interface Choice {
  iphone: boolean;
  android: boolean;
  /** Whether his own iPhone may go out through it. Not there: he has said nothing, and it stays as it is. */
  own?: boolean;
  /** Whether it stays awake on its charger. Not there: the same. */
  awake?: boolean;
  /** Whether people at our VPN go out through it, and how much. Not there: the same. */
  share?: boolean;
  mbits?: number;
  gb?: number;
}

/** Only this program listens there, and only on the Mac itself. */
const DOOR = "http://127.0.0.1:7777/connect";

/**
 * Where the browser goes with the owner's word: to the Mac at which he sits. All of it stands
 * behind the "#", so that it is in no log. `token` is empty for a Mac that is in an account.
 */
export function doorOf(mac: ThisMac, choice: Choice, token: string): string {
  const part = new URLSearchParams({ s: mac.secret, token });
  if (mac.iphone !== "own") part.set("iphone", choice.iphone ? "on" : "off");
  part.set("android", choice.android ? "on" : "off");
  // A program of before refuses an order with a word that it does not know.
  if (mac.own && choice.own !== undefined) part.set("own", choice.own ? "on" : "off");
  // "Never said" stays that for somebody who has switched it to and fro.
  if (mac.awake && choice.awake !== undefined && choice.awake !== (mac.awake === "on")) part.set("awake", choice.awake ? "on" : "off");
  if (mac.share) {
    if (choice.share !== undefined) part.set("share", choice.share ? "on" : "off");
    for (const name of ["mbits", "gb"] as const) {
      const n = choice[name];
      if (n !== undefined && n !== mac[name]) part.set(name, String(n));
    }
  }
  return `${DOOR}#${part}`;
}

/** The same for a computer that only connects. */
export const doorFor = ({ secret }: ThisComputer, token: string) => `${DOOR}#${new URLSearchParams({ s: secret, token })}`;

/**
 * He has pressed the button. `id` names the token, `deadline` says how long it is good, and
 * `account` whose it is, by the mail address, or "" if there is none. The last is not there
 * if the page could not find out.
 */
interface Sent {
  id: string;
  deadline: number;
  account?: string;
}

/** What the page has to know again after the sign-in, and after the way over the Mac. */
export interface Visit {
  mac: ThisMac;
  /** When it is over, on this browser's clock. */
  until: number;
  sent?: Sent & { choice: Choice };
  /** The Mac has said yes. */
  done?: boolean;
}
export interface ComputerVisit extends Pick<Visit, "until" | "done"> {
  computer: ThisComputer;
  sent?: Sent;
}
export type AnyVisit = Visit | ComputerVisit;

const KEY = "iogrid-this-mac";
/** So long the program waits for its secret. */
export const VISIT_MS = 30 * 60_000;

/**
 * Not the storage of the tab: a sign-in by mail goes on in another one. A browser that keeps
 * nothing works too, for somebody who is signed in.
 */
export function keep(visit: AnyVisit | null): void {
  try {
    if (visit) localStorage.setItem(KEY, JSON.stringify(visit));
    else localStorage.removeItem(KEY);
  } catch {
    // It has no storage, or it is full.
  }
}

export function kept(): AnyVisit | null {
  try {
    const visit = JSON.parse(localStorage.getItem(KEY) ?? "null") as AnyVisit | null;
    if (visit && visit.until > Date.now()) return visit;
  } catch {
    // The same, or it is from another version of this page.
  }
  keep(null);
  return null;
}
