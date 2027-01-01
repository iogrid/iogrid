"use client";

import { browserApi } from "@/lib/api";
import { read, useLook } from "@/lib/look";

export interface Wish {
  mail: string;
  /** "invitation", or the thing that is not open yet. */
  what: string;
  /** What somebody wants to do here, with an invitation. */
  wants?: string;
  asked_at: string;
  invited: boolean;
  /** Somebody has signed in with this address before. */
  account?: boolean;
}
export type Wishes = { wishes: Wish[]; all: number };

export interface Person {
  mail: string;
  invited: boolean;
  account: boolean;
  /** The first time that this person asked for anything. */
  since: string;
  /** What this person asks for, in words. */
  asks: string[];
  /** Asks to come in, and not only to hear when something opens. */
  wantsIn: boolean;
  /** Asks for the VPN on the iPhone: its app has testers of its own, and an invitation alone does not bring it. */
  wantsApp: boolean;
}

const PATH = "/api/v1/admin/wishes";

const WANTS: Record<string, string> = {
  "": "to come in",
  phone: "a phone",
  mac: "to share a computer",
  both: "a phone, and to share a computer",
  vpn: "the VPN",
};
const OPENS: Record<string, string> = {
  vpn: "a mail when the VPN opens",
  small: "a mail when small Macs get work",
  box: "a mail when containers open",
  gpu: "a mail when graphics power opens",
  home: "a mail when internet for companies opens",
};

/** One row for each address, in the order of the list. */
export function people(wishes: Wish[]): Person[] {
  const by = new Map<string, Person>();
  for (const w of wishes) {
    const p = by.get(w.mail) ?? { mail: w.mail, invited: w.invited, account: w.account === true, since: w.asked_at, asks: [], wantsIn: false, wantsApp: false };
    if (w.asked_at < p.since) p.since = w.asked_at;
    if (w.what === "invitation") p.wantsIn = true;
    if (w.what === "invitation" && w.wants === "vpn") p.wantsApp = true;
    p.asks.push((w.what === "invitation" ? WANTS[w.wants ?? ""] : OPENS[w.what]) ?? [w.what, w.wants].filter(Boolean).join(": "));
    by.set(w.mail, p);
  }
  return [...by.values()];
}

/** Who asks to come in and has no answer. */
export const asking = (all: Person[]) => all.filter((p) => !p.invited && p.wantsIn);
/** Who may come in and waits for the app on the iPhone. The wish stands there until somebody deletes it. */
export const askingForApp = (all: Person[]) => all.filter((p) => p.invited && p.wantsApp);
/** Who may come in and has never been here. The service knows it only of those who asked at the website. */
export const notHereYet = (all: Person[]) => all.filter((p) => p.invited && !p.account);

export const useWishes = () => useLook(() => read<Wishes>(PATH));

/** Puts an address on the list of who may sign in, and says whether a mail tells the person. The same however often. */
export const invite = async (mail: string) => (await browserApi().post<{ mailed?: boolean } | undefined>(`${PATH}/invite`, { mail }))?.mailed === true;
/** Deletes what was left with an address. An invitation stays. */
export const forget = (mail: string) => browserApi().post(`${PATH}/forget`, { mail });

export const writeTo = (mail: string) => `mailto:${encodeURIComponent(mail)}`;
