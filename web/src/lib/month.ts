/**
 * The code of a month of the VPN (docs/contracts/vpn-month-v1.md). It is made here, in the browser of whoever buys, and
 * nothing of it goes to us: a month is paid with a fingerprint that leads back to nothing, and only a device opens it. So
 * neither the code nor what a device sends may ever stand in an address or in a call of this website.
 */
const LETTERS = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
const LENGTH = 20;
const PICTURED = "iogrid-month:";

/** So many months one code has at most. */
export const MOST = 120;

/** 100 bits: each letter is one of 32, so no remainder makes one of them more likely. */
export const newCode = () => Array.from(crypto.getRandomValues(new Uint8Array(LENGTH)), (byte) => LETTERS[byte % LETTERS.length]).join("");

/** As people read it: "0123-4567-89AB-CDEF-GHJK". */
export const grouped = (code: string) => code.match(/.{4}/g)!.join("-");

/** What the picture of it says to the camera of a device. */
export const pictured = (code: string) => PICTURED + code;

/** A code as somebody types or pastes it. Null: this is none. */
export function typed(text: string): string | null {
  const code = text
    .trim()
    .replace(PICTURED, "")
    .toUpperCase()
    .replace(/[\s-]/g, "")
    .replace(/O/g, "0")
    .replace(/[IL]/g, "1");
  return code.length === LENGTH && [...code].every((letter) => LETTERS.includes(letter)) ? code : null;
}

async function print(what: string, of: string): Promise<string> {
  const bytes = new TextEncoder().encode(`ioGrid VPN month, ${what}\n${of}`);
  return Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

/** What a month of a code is paid with; the first month is 1. */
export async function paidWith(code: string, month: number): Promise<string> {
  let secret = await print("code", code);
  for (let n = 1; n < month; n++) secret = await print("next", secret);
  return print("paid", await print("open", secret));
}

/** What this browser keeps of it. */
export interface Month {
  code: string;
  /** Somebody has copied it, saved it or written it down: only then it may be paid. */
  kept: boolean;
  /** So many months are paid with it, as far as we have heard. Never fewer. */
  paid: number;
  /** A payment of the month after those has left at this time, and nobody has heard yet what became of it. */
  sent?: number;
  /** Before this time not all that is paid can be over: a month has 30 days, and they begin with its first use. */
  until?: number;
}

const THIRTY_DAYS = 30 * 86_400_000;

/**
 * Where it is kept: by balance, and by the person who is signed in. Two who look after the same balance at one computer do
 * not see each other's code, and whoever has signed out finds his own again.
 */
export const monthPlace = (person: string, workspace: string) => `iogrid.vpn-month.${person}.${workspace}`;

const time = (of: unknown) => (typeof of === "number" && Number.isFinite(of) ? of : undefined);

/** Null: there is none, or this browser keeps nothing. */
export function readMonth(place: string): Month | null {
  try {
    const { code, kept, paid, sent, until } = JSON.parse(window.localStorage.getItem(place) ?? "null") as Month;
    return typed(code) === code && Number.isInteger(paid) ? { code, kept: kept === true, paid, sent: time(sent), until: time(until) } : null;
  } catch {
    return null;
  }
}

function write(place: string, month: Month): Month | null {
  try {
    window.localStorage.setItem(place, JSON.stringify(month));
  } catch {
    // What is there then says it.
  }
  return readMonth(place);
}

/** `until`, when so many months are paid and `before` is what was known. */
const lasts = (paid: number, before: Month | null) => {
  const more = paid - (before?.paid ?? 0);
  return more > 0 ? Math.max(before?.until ?? 0, Date.now()) + more * THIRTY_DAYS : before?.until;
};

/**
 * Keeps it, and gives back what is kept then. Null: this browser keeps nothing, and then nobody may pay here. Another code
 * that is there already stays, for a month may be paid with it: only `forgetMonth` takes it away.
 */
export const keepMonth = (place: string, month: Month): Month | null =>
  readMonth(place) ? changeMonth(place, month.code, month) : write(place, { ...month, until: lasts(month.paid, null) });

/**
 * Changes what is kept of this code, and gives back what is there then. A code that somebody has taken out meanwhile does
 * not come back by it.
 */
export function changeMonth(place: string, code: string, to: Partial<Month>): Month | null {
  const before = readMonth(place);
  if (before?.code !== code) return before;
  const paid = Math.max(before.paid, to.paid ?? 0);
  // One month more, and we have heard what became of the payment.
  const sent = paid > before.paid ? undefined : "sent" in to ? to.sent : before.sent;
  return write(place, { code, kept: before.kept || to.kept === true, paid, sent, until: lasts(paid, before) });
}

/** What another page may say of a paid month: never its code. */
export interface Running {
  /** At least until then one runs. */
  until?: number;
  /** All that this browser knows of can be over. */
  over: boolean;
  /** The code is in this browser. */
  here: boolean;
}

/**
 * From what this browser keeps and from the lines of the balance, which name the day a month was paid and no code: so
 * somebody at another computer hears of his month too. Null: nothing is paid, or so long ago that it may be over and the
 * code is not here.
 */
export function running(month: Month | null, lines: readonly { kind: string; at: string }[]): Running | null {
  const here = !!month?.paid;
  const until = Math.max((here && month.until) || 0, ...lines.filter((l) => l.kind === "vpn").map((l) => Date.parse(l.at) + THIRTY_DAYS));
  if (until > Date.now()) return { until, over: false, here };
  return here ? { over: !!month.until, here } : null;
}

export function forgetMonth(place: string): void {
  try {
    window.localStorage.removeItem(place);
  } catch {
    // Then it has kept nothing either.
  }
}

/** Another tab of this browser has changed it. */
export function onMonth(place: string, changed: () => void): () => void {
  const hear = (e: StorageEvent) => (e.key === place || e.key === null) && changed();
  window.addEventListener("storage", hear);
  return () => window.removeEventListener("storage", hear);
}
