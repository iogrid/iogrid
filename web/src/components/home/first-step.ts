import { VPN } from "@/content/products";
import { PLACES } from "@/design";
import { ask } from "@/lib/door";
import { useHere } from "@/lib/use-here";
import type { Here } from "@/lib/vpn";

/** Whether this installation has the VPN for a Mac, for Windows and for Android (src/lib/hosts.ts). For Linux it is always there. */
export interface Packages {
  mac: boolean;
  windows: boolean;
  android: boolean;
}

export interface FirstStep {
  /** Stands after "Nothing yet.", so "none" is GRID. */
  says: string;
  word: string;
  href: string;
}

/**
 * What somebody does first who has nothing here yet. He need not buy anything for it: some of the VPN is free, where
 * the device in front of him can have it. On every other device it is a look at the phones, and what they cost.
 * `guess`: what the request said of that device.
 */
export function useFirstStep(guess: Here | null, { mac, windows, android }: Packages): FirstStep {
  const here = useHere(guess);
  const vpn = { says: `The VPN needs none: ${VPN.freeGB} GB a month are free.`, word: "Get the VPN" };
  // As on /vpn: whoever is signed in is invited already, and asks for the app.
  if (here === "iPhone") return { ...vpn, href: ask("vpn") };
  if (here === "Linux" || (here === "Mac" && mac) || (here === "Windows" && windows) || (here === "Android" && android)) return { ...vpn, href: VPN.page };
  return { says: "A phone in this browser is the first thing to try.", word: "See the phones", href: PLACES.phones };
}
