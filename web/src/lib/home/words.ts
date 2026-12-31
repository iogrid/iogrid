import type { Side } from "@/design";
import { boxOf, earns, inTrouble, macSays, osOf } from "@/lib/home/macs";
import type { Phone } from "@/lib/phones";
import type { Wallet } from "@/lib/wallet";

/** What stands at the two ends of the bar, and what a phone does. What a Mac says of itself: lib/home/macs.ts. */

/** Which part did not answer. While the first answer is on its way it is none. */
const unknown = (read: Wallet) => (read.loading ? "one moment" : "no answer");

export function macSide(read: Wallet): Side {
  const { macs } = read;
  if (!macs) return { name: "Computers", says: unknown(read), on: false };
  if (macs.length === 0) return { name: "Computers", says: "none yet", on: false };
  const on = macs.some(earns);
  const trouble = !on && macs.some(inTrouble);
  if (macs.length > 1) return { name: "Computers", says: `${macs.filter(earns).length} of ${macs.length} earn`, on, trouble };
  return { name: macs[0]!.mac ? "Mac" : "Computer", says: macSays(macs[0]!).short, on, trouble, os: osOf(macs[0]!), box: boxOf(macs[0]!) };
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
  if (phones.length === 1) return { name: "Phone", says: open ? "is open" : "is paused", on: open > 0, os: phones[0]!.platform };
  return { name: "Phones", says: open ? `${open} of ${phones.length} open` : "all paused", on: open > 0 };
}
