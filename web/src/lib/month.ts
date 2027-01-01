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
}

/** By balance: whoever signs in here with another one does not see it. */
const place = (workspace: string) => `iogrid.vpn-month.${workspace}`;

/** Null: there is none, or this browser keeps nothing. */
export function readMonth(workspace: string): Month | null {
  try {
    const { code, kept, paid } = JSON.parse(window.localStorage.getItem(place(workspace)) ?? "null") as Month;
    return typed(code) === code && Number.isInteger(paid) ? { code, kept: kept === true, paid } : null;
  } catch {
    return null;
  }
}

/**
 * Keeps it, and gives back what is kept then. Null: this browser keeps nothing, and then nobody may pay here. Another code
 * that is there already stays, for a month may be paid with it: only `forgetMonth` takes it away.
 */
export function keepMonth(workspace: string, month: Month): Month | null {
  const before = readMonth(workspace);
  if (before && before.code !== month.code) return before;
  const now: Month = { code: month.code, kept: month.kept || before?.kept === true, paid: Math.max(month.paid, before?.paid ?? 0) };
  try {
    window.localStorage.setItem(place(workspace), JSON.stringify(now));
  } catch {
    // What is there then says it.
  }
  return readMonth(workspace);
}

export function forgetMonth(workspace: string): void {
  try {
    window.localStorage.removeItem(place(workspace));
  } catch {
    // Then it has kept nothing either.
  }
}

/** Another tab of this browser has changed it. */
export function onMonth(workspace: string, changed: () => void): () => void {
  const hear = (e: StorageEvent) => (e.key === place(workspace) || e.key === null) && changed();
  window.addEventListener("storage", hear);
  return () => window.removeEventListener("storage", hear);
}
