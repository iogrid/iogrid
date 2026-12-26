import type { Side } from "@/design";
import type { HomeMac } from "@/lib/home/answer";
import { inMinutes, when, type Phone } from "@/lib/phones";
import type { Wallet } from "@/lib/wallet";

/**
 * What a Mac says of itself, and what a phone does: the same words in the bar and on Home. Nothing stands
 * here that the answers of today cannot tell, so nobody reads that a Mac rests or what it will earn next.
 */

const NUMBERS = ["No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten"];
export const count = (n: number) => NUMBERS[n] ?? String(n);
const small = (n: number) => count(n).toLowerCase();

/** It earns: what runs on it is somebody else's. What its owner orders himself is free, and brings nothing. */
export const earns = (m: HomeMac) => m.state === "works" && m.now.some((r) => !r.own);
export const inTrouble = (m: HomeMac) => m.state === "silent" || m.state === "refused";

export interface Says {
  /** The headline is the name and this behind it. */
  is: string;
  text: string;
  /** The one step that helps, on the page of the Macs. */
  step?: string;
  /** For the bar: two or three words. */
  short: string;
}

const runs = (m: HomeMac): string => {
  const paid = m.now.filter((r) => !r.own);
  if (paid.length === 0) return "What you order yourself earns nothing on your own Mac.";
  if (paid.length > 1) return `${count(paid.length)} orders of others run on it.`;
  const { phone, minutes } = paid[0]!;
  const what = phone ? "Somebody’s phone" : "Somebody’s app is built on it";
  return minutes > 0 ? `${what}, ${inMinutes(minutes)} so far.` : `${what}, it is just starting.`;
};

export function macSays(m: HomeMac): Says {
  switch (m.state) {
    case "works":
      return earns(m) ? { is: "is earning.", text: runs(m), short: "earns" } : { is: "works for you.", text: runs(m), short: "works for you" };
    case "waits":
      return { is: "is ready.", text: "Nobody needs it right now. It starts by itself.", short: "is ready" };
    case "paused":
      return { is: "is paused.", text: "You paused it. It takes no work until you say so on the Mac itself.", step: "How it goes on", short: "is paused" };
    case "silent":
      return {
        is: "is silent.",
        text: `${m.seen ? `No sign ${sign(m.seen)}` : "No sign yet"}. It sleeps, is off, or has no internet. What it earned is safe.`,
        step: "What can I do?",
        short: "is silent",
      };
    case "prepares":
      return { is: "is getting ready.", text: "That takes an hour or more. Leave it switched on and awake. You can close this page.", short: "gets ready" };
    case "checked":
      return { is: "is being looked at.", text: "ioGrid tries each Mac before phones may run on it.", short: "we look at it" };
    case "off":
      return { is: "takes no work.", text: "Building apps and running phones is switched off on it. That is the work that is paid.", step: "Switch it on", short: "is off" };
    case "refused":
      return { is: "cannot earn yet.", text: m.why ?? "", step: "What can I do?", short: "not yet" };
    case "small":
      return { is: "is connected.", text: m.why ?? "", short: "is connected" };
    default:
      return { is: "is connected.", text: m.why ?? "", step: "See more", short: "is connected" };
  }
}

const sign = (at: string) => {
  const said = when(at);
  return said.startsWith("at ") ? `since ${said.slice(3)}` : `since ${said.slice(3)}`;
};

/** "Two of five Macs earn." */
export function macsSay(macs: HomeMac[]): string {
  const earn = macs.filter(earns).length;
  const what = macs.every((m) => m.mac) ? "Macs" : "machines";
  if (earn === 0) return `None of your ${small(macs.length)} ${what} earns right now.`;
  if (earn === macs.length) return `All ${small(earn)} ${what} earn.`;
  return `${count(earn)} of ${small(macs.length)} ${what} earn${earn === 1 ? "s" : ""}.`;
}

/** Which part did not answer. While the first answer is on its way it is none. */
const unknown = (read: Wallet) => (read.loading ? "one moment" : "no answer");

export function macSide(read: Wallet): Side {
  const { macs } = read;
  if (!macs) return { name: "Macs", says: unknown(read), on: false };
  if (macs.length === 0) return { name: "Macs", says: "none yet", on: false };
  const on = macs.some(earns);
  const trouble = !on && macs.some(inTrouble);
  if (macs.length > 1) return { name: "Macs", says: `${macs.filter(earns).length} of ${macs.length} earn`, on, trouble };
  return { name: macs[0]!.mac ? "Mac" : "Machine", says: macSays(macs[0]!).short, on, trouble };
}

export const isOpen = (p: Phone) => p.state === "running";

/** The ones that are there: open ones first, then the ones that were used last. */
export const inOrder = (phones: Phone[]): Phone[] =>
  phones
    .filter((p) => p.state !== "deleted")
    .sort((a, b) => Number(isOpen(b)) - Number(isOpen(a)) || Date.parse(b.last?.at ?? "0") - Date.parse(a.last?.at ?? "0") || 0);

export function phoneSays(p: Phone): string {
  if (p.state === "saving") return "Is being saved";
  if (!isOpen(p)) return "Paused";
  return p.opening && p.opening.state !== "running" ? "Is starting" : "Open";
}

export function phoneSide(read: Wallet): Side {
  if (!read.phones) return { name: "Phones", says: unknown(read), on: false };
  const phones = inOrder(read.phones.phones);
  if (phones.length === 0) return { name: "Phones", says: "none yet", on: false };
  const open = phones.filter(isOpen).length;
  if (phones.length === 1) return { name: "Phone", says: open ? "is open" : "is paused", on: open > 0 };
  return { name: "Phones", says: open ? `${open} of ${phones.length} open` : "all paused", on: open > 0 };
}
