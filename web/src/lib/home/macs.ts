import { FIRST_MINUTES, MAC_NEEDS, MINUTE_GRID, onlyPhones } from "@/content/products";
import type { Os, OsMark } from "@/design";
import { boxNamed } from "@/design/device";
import type { HomeMac } from "@/lib/home/answer";
import { listed, type Lacks } from "@/lib/machine";
import { clock, inMinutes } from "@/lib/phones";
import type { EarningBuild, RunningNow } from "@/lib/types";

/**
 * What a Mac says of itself: the same words in the bar, on Home, in the list and on its page. Nothing stands
 * here that the answers of today cannot tell, so nobody reads that a Mac rests, how many minutes it still needs,
 * or what it will earn next.
 */

const NUMBERS = ["No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten"];
export const count = (n: number) => NUMBERS[n] ?? String(n);
export const small = (n: number) => count(n).toLowerCase();

/** It earns: what runs on it is somebody else's. What its owner orders himself is free, and brings nothing. */
export const earns = (m: HomeMac) => m.state === "works" && m.now.some((r) => !r.own);
/** Its sign: Apple, Windows or Linux. */
export const osOf = (m: HomeMac): Os => (m.mac ? "mac" : /windows/i.test(`${m.about.system ?? ""} ${m.about.program?.platform ?? ""}`) ? "win" : "linux");
/** Its box, as its model tells it, or its names: the one of its owner, and the one that its network gave it. */
export const boxOf = (m: HomeMac) => boxNamed(osOf(m), `${m.name} ${m.about.technical ?? ""}`, m.about.model);
/** What the small mark on its sign says. */
export const markOf = (m: HomeMac): OsMark | undefined => (m.state === "silent" || m.state === "paused" ? m.state : undefined);
export const inTrouble = (m: HomeMac) => ["silent", "refused", "stopped", "old"].includes(m.state);

export const day = (ms: number) => new Date(ms).toLocaleDateString("en-GB", { day: "numeric", month: "long" });
export const today = (iso: string) => new Date(iso).toDateString() === new Date().toDateString();
/** "09:12", and with the day when that was not today. */
export const onThatDay = (iso: string) => (today(iso) ? clock(iso) : `${day(Date.parse(iso))}, ${clock(iso)}`);

/** "at 09:12", "on 24 December, 09:12". */
export const when = (iso: string) => `${today(iso) ? "at" : "on"} ${onThatDay(iso)}`;

const nano = (amount: string) => (/^\d+$/.test(amount) ? BigInt(amount) : 0n);

/**
 * What was paid for these since each began, and how much of it is their owner's, in the unit of the ledger. A part
 * of it may be booked already: this is never added to a sum of the books.
 */
export const shareOf = (now: RunningNow[], share: number | undefined): bigint =>
  share === undefined ? 0n : (now.filter((r) => !r.own).reduce((sum, r) => sum + nano(r.charged), 0n) * BigInt(Math.round(share))) / 100n;

export interface Says {
  /** The headline is the name with these around it. */
  before?: string;
  is?: string;
  text: string;
  /** The one step that helps, on its own page. */
  step?: string;
  /** For the bar: two or three words. */
  short: string;
}

const MINUTE = BigInt(MINUTE_GRID * 1e9);

function works(m: HomeMac): Says {
  const paid = m.now.filter((r) => !r.own);
  if (paid.length === 0) {
    if (m.now.some((r) => r.program)) {
      return { is: "runs your program.", text: `Your own program on your own ${kind(m)}: it costs you nothing, and brings nothing.`, short: "runs your program" };
    }
    const phone = m.now.some((r) => r.phone);
    return phone
      ? { is: "runs your phone.", text: "Your own phone on your own Mac: it costs you nothing, and brings nothing.", short: "runs your phone" }
      : { is: "builds your app.", text: "Your own app on your own Mac: it costs you nothing, and brings nothing.", short: "builds your app" };
  }
  return { is: "is earning.", text: whatRuns(paid), short: "earns" };
}

function whatRuns(paid: RunningNow[]): string {
  if (paid.length > 1) return `${count(paid.length)} ${paid.some((r) => r.program) ? "orders" : "phones and apps"} of others are on it.`;
  const { phone, program, minutes, charged } = paid[0]!;
  if (program) return minutes === 0 ? "Somebody’s program. It is just starting." : `Somebody’s program, ${inMinutes(minutes)} so far.`;
  if (minutes === 0) return phone ? "Somebody’s phone. It is just opening." : "It begins to build somebody’s app.";
  if (!phone) return `It builds somebody’s app, ${inMinutes(minutes)} so far.`;
  // Its owner sees that it goes slower now, and reads why.
  const cheaper = nano(charged) < BigInt(minutes) * MINUTE;
  return `Somebody’s phone, ${inMinutes(minutes)} so far.${cheaper ? ` A phone brings most in the first ${FIRST_MINUTES} minutes of its day.` : ""}`;
}

/** Two or three lines of it, in whole sentences, for Home: the page of the computer has the rest. */
export function brief(text: string): string {
  const [first = text, ...rest] = text.match(/.+?[.!?](?=\s+[A-Z“]|$)\s*/gs) ?? [text];
  let said = first;
  for (const one of rest) {
    if ((said + one).trim().length > 100) break;
    said += one;
  }
  return said.trim();
}

/** Windows and Linux computers can be connected too. */
export const kind = (m: HomeMac) => (m.mac ? "Mac" : "computer");

const AT_THE_MAC = "It goes on only there: “iogridd resume” in its Terminal.";

/** What becomes of the work that is on it when it is paused. */
export const whatItHas = ({ now }: HomeMac) =>
  [
    now.some((r) => !r.phone && !r.program) && " A build that runs there goes to its end.",
    now.some((r) => r.phone) && " A phone that is open there closes within some minutes.",
    now.some((r) => r.program) && " A program that runs there ends.",
  ]
    .filter(Boolean)
    .join("");

/** A pause closes no connection of a customer. Which are open is not known here, only that there may be some. */
export const openLines = (m: HomeMac) => (m.about.does.connection ? " Internet connections that others still have open there go to their end." : "");

/** The two pauses are two: the website ends only its own. */
function paused(m: HomeMac): Says {
  const says = (text: string): Says => ({ is: "is paused.", short: "is paused", text: text + openLines(m) });
  const { here, at, there } = m.paused ?? { here: false, there: true };
  if (!here) return says(`It was paused at the ${kind(m)} itself. ${AT_THE_MAC}`);
  const you = `You paused it${at ? ` ${when(at)}` : ""}`;
  if (there) return says(`${you}, and it was paused at the ${kind(m)} itself too: that one ends only there, with “iogridd resume” in its Terminal.`);
  return says(`${you}.${whatItHas(m)} It takes no work until you say so.`);
}

/** "Phones and app builds need 8 GB of memory, and this Mac has 4." */
export const needs = (m: HomeMac, { needs, has }: Lacks) => `Phones and app builds need ${needs}, and this ${kind(m)} ${has}.`;

function tooSmall(m: HomeMac): string {
  const why = m.lacks ? `${needs(m, m.lacks)} ` : "";
  // One that shares its connection already does not wait for that.
  if (m.about.does.connection) return `${why}Others can use its internet, and that brings nothing yet.`;
  if (!m.mac) return `${why}Its turn comes with the programs of other people. That is not open yet.`;
  return `${why}Its turn comes with the VPN, by sharing a little of your internet. That is not open yet.`;
}

/** What a computer can be added for, as its owner reads it. */
const WORK: Record<string, string> = {
  WORKLOAD_TYPE_IOS_BUILD: "iPhone builds",
  WORKLOAD_TYPE_ANDROID_BUILD: "Android builds",
  WORKLOAD_TYPE_PROGRAM: "programs",
  WORKLOAD_TYPE_BANDWIDTH: "sharing its internet",
  WORKLOAD_TYPE_DOCKER: "containers",
  WORKLOAD_TYPE_GPU: "work for its graphics card",
};

/** What its internet connection counts as, in a sentence. Undefined: our server has not said it. */
export function countsAs(m: HomeMac): string | undefined {
  const { uplink } = m.about.program ?? {};
  if (!uplink) return undefined;
  if (uplink.kind === "unknown") return `The address that this ${kind(m)} reaches us from does not tell whether it is in a home or in a data center.`;
  const then = { fixed: ", and that address stays the same", changing: ", and that address changes", unknown: "" }[uplink.address];
  return `By the address that this ${kind(m)} reaches us from, its internet counts as one in a ${uplink.kind === "home" ? "home" : "data center"}${then}.`;
}

/** What ioGrid holds it to, and what lifts that. Undefined: there is no such limit. */
export function limitOf(m: HomeMac): string | undefined {
  const { only } = m.about;
  return only && limitWords(only, kind(m));
}

/** The same for a page that has only the limit. `it` is "Mac" or "computer". */
export function limitWords(only: string[], it: string): string {
  const what = only.length > 0 ? `was added for ${listed(only.map((k) => WORK[k] ?? "other work"))} and nothing else, so nobody opens a phone on it` : "may do nothing for others";
  return `This ${it} ${what}. No switch here or on the ${it} changes that. To use it for more, write to us at support@iogrid.org.`;
}

/** So the reason begins where nobody has said no: the look before belonged to the program that was there (same_computer.go). */
const SET_UP_AGAIN = "it was set up again";

/** Whether ioGrid has looked at it, before phones and private apps come. */
function look(m: HomeMac): Says {
  const { askedAt, answeredAt, reason } = m.about.check ?? {};
  const phones = !m.about.only;
  const until = m.about.phonesAlone && !m.about.does.iphone ? "Until then nothing runs on it." : "Until then it builds only apps whose code is public.";
  if (askedAt && !answeredAt) {
    return { before: "We look at", text: `You asked ${when(askedAt)}, and the answer comes here within a day. ${until}`, short: "we look at it" };
  }
  if (answeredAt && reason?.startsWith(SET_UP_AGAIN)) {
    return {
      is: "waits for our look.",
      text: `It was set up again, so we have to look at it once more. Ask us, the answer comes within a day. ${until}`,
      step: "Ask us to look",
      short: "ask us to look",
    };
  }
  if (answeredAt) {
    return { is: phones ? "is not ready for phones." : "is not ready for private apps.", text: `We looked at it and said no: ${sentence(reason ?? "ask us why.")}`, step: "Ask again", short: "not yet" };
  }
  return {
    is: "waits for our look.",
    text: `${phones ? "Phones and private" : "Private"} apps come only to a Mac that ioGrid has looked at. Ask us, the answer comes within a day. ${until}`,
    step: "Ask us to look",
    short: "ask us to look",
  };
}

/** What comes after the reason of a computer that cannot work. Some reasons say themselves what they wait for, and one waits for its owner. */
function goesOn(m: HomeMac): string {
  const why = m.why ?? "";
  if (/; it (waits for a new version of iogridd|goes on by itself when that is over)$/.test(why)) return "";
  if (/`softwareupdate [^`]+` brings it$/.test(why)) return ` Type that in the Terminal of the ${kind(m)}. Then it goes on by itself.`;
  return " It tries again by itself.";
}

const sentence = (text: string) => (/[.?]$/.test(text.trim()) ? text.trim() : `${text.trim()}.`);

export function macSays(m: HomeMac): Says {
  switch (m.state) {
    case "works":
      return works(m);
    case "waits":
      return { is: "is ready.", text: `Nobody needs it right now. It starts by itself.${m.space ? " The iPhone waits for more room." : ""}${m.adds ? " Android is being made ready." : ""}`, short: "is ready" };
    case "paused":
      return paused(m);
    case "silent":
      return {
        is: "is silent.",
        text: `${m.seen ? `No sign ${since(m.seen)}` : "No sign yet"}. It sleeps, is off, or has no internet. What it earned is safe.`,
        step: "What can I do?",
        short: "is silent",
      };
    case "full":
      return {
        is: "has too little room.",
        text: `Its disk is nearly full: ${m.space?.free} GB are free, and it needs ${m.space?.needed}. It takes nothing new until there is more, then it goes on by itself.`,
        short: "needs room",
      };
    case "prepares": {
      const it = "Leave it switched on and awake. You can close this page.";
      return m.adds
        ? { is: "sets up more.", text: `What it could do before is ready. Nothing new comes to it until this is done, in ten minutes or more. ${it}`, short: "sets up more" }
        : { is: "is getting ready.", text: `That takes ${m.about.does.iphone || m.about.phonesAlone ? "an hour" : "ten minutes"} or more. ${it}`, short: "gets ready" };
    }
    case "changes":
      return { is: "is changing over.", text: m.why ?? "", short: "changes over" };
    case "checked":
      return look(m);
    case "off":
      return {
        is: "is switched off.",
        text: m.lacks
          ? `${needs(m, m.lacks)} Bring macOS up to date, then switch it on at the Mac itself.`
          : m.about.phonesAlone
            ? `${onlyPhones(m.about.memory ?? MAC_NEEDS.phones.memory)} ${m.about.phonesAlone === "newer" ? `First it needs version ${MAC_NEEDS.phones.since} of the program. Then only you can switch the phones on, at the Mac itself.` : "They are off, so it earns nothing. Only you can switch them on, at the Mac itself."}`
            : `It builds no apps${m.about.only ? "" : " and runs no phones"}, so it earns nothing. Only you can switch that on, at the Mac itself.`,
        step: "How to switch it on",
        short: "is off",
      };
    case "old":
      return { is: "needs its new version.", text: `It takes no work until it has version ${m.why ?? "that we ask for"}.`, step: "See more", short: "needs an update" };
    case "refused": {
      // What went wrong is a line of a tool here.
      const again = /; the next try is at (.+)$/s.exec(m.why ?? "")?.[1];
      const text = again ? `Something went wrong while it got ready. It tries again at ${again}, by its own clock.` : `It says: ${sentence(m.why ?? "")}${goesOn(m)}`;
      return { is: "cannot work right now.", text, short: "not now" };
    }
    case "stopped":
      return {
        is: "takes no work.",
        text: m.why
          ? `ioGrid has stopped it: ${sentence(m.why)} It gets nothing new. A build that runs there is finished, and an open phone stays until its user closes it. Questions? Write to us at support@iogrid.org.`
          : "ioGrid has stopped it. Write to us at support@iogrid.org.",
        short: "is stopped",
      };
    case "small":
      return { is: "is connected.", text: limitOf(m) ?? tooSmall(m), short: "is connected" };
    default:
      return { is: "is connected.", text: m.why ?? "", short: "is connected" };
  }
}

/** "since 09:12", "since 24 December, 09:12": as in the list of what ran on it. */
const since = (at: string) => `since ${onThatDay(at)}`;

/** It is too small, or of another kind: phones and builds never come to it, and that is no fault of its owner. */
export const never = ({ lacks, about: { does } }: HomeMac) => !!lacks && !lacks.soon && !does.iphone && !does.android;

/** What its owner can press on any device: pause it, or take back the pause that he set here. */
export function press(m: HomeMac): "pause" | "go on" | undefined {
  if (m.state === "stopped") return undefined;
  if (m.paused) return m.paused.here ? "go on" : undefined;
  if (m.state === "silent") return undefined;
  const { iphone, android, connection } = m.about.does;
  return iphone || android || connection ? "pause" : undefined;
}

/** "Two of five computers earn." */
export function macsSay(macs: HomeMac[]): string {
  const earn = macs.filter(earns).length;
  if (earn === 0) return `None of your ${small(macs.length)} computers earns right now.`;
  if (earn === macs.length) return `All ${small(earn)} computers earn.`;
  return `${count(earn)} of ${small(macs.length)} computers earn${earn === 1 ? "s" : ""}.`;
}

/** Of what the ledger has for one of them: what has not arrived yet. What is held back is in no sum. */
export const onItsWay = (b: EarningBuild): bigint => nano(b.waiting ?? "0") + nano(b.payable ?? "0") + nano(b.in_payout ?? "0");
