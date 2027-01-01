import { KEPT_DAYS } from "@/content/products";
import { short } from "@/design/amount";
import { ApiError, browserApi } from "@/lib/api";
import { isPhone } from "@/lib/demo/calls";
import type { DemoState } from "@/lib/demo/protocol";
import type { Voice } from "@/lib/demo/voice";
import { VISITOR, away, notYet } from "@/lib/demo/voice";
import { whichCan, type Words } from "@/lib/demo/words";
import { formatGrid } from "@/lib/grid";
import type { PhoneSize } from "@/lib/phone-size";
import type { Platform } from "@/lib/platform";
import { NOT_A_MEMBER } from "@/lib/team";

/** The phones in the browser that belong to a workspace (docs/adr/0008-phones-that-stay.md). */

export interface Phone {
  id: string;
  name: string;
  app: string;
  platform: Platform;
  /** The one that it opens with the next time. Not there where there is no choice. */
  size?: PhoneSize;
  /** False: it is gone after it was open once. */
  stays: boolean;
  /** saving: it is closed, and the Mac still saves what was done in it. */
  state: "paused" | "running" | "saving" | "deleted";
  /** While it runs. */
  opening?: DemoState & { number: number; picture_at?: string; /** The one that it has now. */ size?: PhoneSize };
  /** How it was closed the last time. */
  last?: { at: string; reason: string; /** Its Mac had no line then. */ away?: boolean };
  /** It has a home screen, and takes more apps. */
  whole?: boolean;
  /** What is done in it is there again the next time. */
  keeps_data?: boolean;
  /** What is saved now, and what was saved before that. */
  data?: Kept;
  before?: Kept;
  /** Why the end of the last opening is in no save, or why it did not start with what is saved. */
  trouble?: string;
  /** While it is saving: until then at the latest. */
  saves_until?: string;
  /** A deleted one can be brought back until then. */
  gone_at?: string;
  /** All that he has put on it, the oldest first. `app` is the first of them. It may have none: then it has what the system brings. */
  apps?: AppOnPhone[];
  /** Not there while nobody can say it, and for a phone that is open since before phones had two prices. */
  cost?: PhoneCost;
  /** Since then there are no tokens for what is saved in it. Nothing of it is deleted for that. */
  storage_unpaid_since?: string;
}

/**
 * What a phone costs now (docs/adr/0004-paying-for-builds.md, section 4). The first minutes of its day have one
 * price, each one after them a much lower one. Its day has 24 hours and begins with its first minute.
 */
export interface PhoneCost {
  price_per_minute: string;
  low_price_per_minute: string;
  first_minutes: number;
  /** So many of the first minutes are left now. */
  first_minutes_left: number;
  /** The end of the day that has begun. */
  day_ends_at?: string;
  /** So long the tokens last for it, together with all phones that are open. */
  minutes: number;
  /** It runs on the Mac of its own owner. */
  free?: boolean;
  /** For what is saved in it: each day, and for how many GB. */
  storage_per_day: string;
  storage_gb: number;
  /** One GB for one day. */
  gb_day: string;
  /** Since it was opened. */
  used_minutes?: number;
  used?: string;
}

export interface AppOnPhone extends Sent {
  id: string;
  app: string;
  /** The phone is open without it, or with an older version of it. */
  waits?: boolean;
  /** It did not get onto the phone the last time. */
  not_installed?: boolean;
}

export interface Kept {
  version: number;
  saved_at: string;
  bytes?: number;
}

/** What a phone can be made with. */
export interface PhoneApp {
  build_id: string;
  artifact: string;
  platform: Platform;
  git_ref?: string;
  /** From somebody's own device. */
  sent?: boolean;
  built_at: string;
}

/** Amounts are whole numbers of 0.000000001 GRID in a string (grid.ts). */
export interface PhoneCredit {
  balance: string;
  /** What something new can use. */
  available: string;
  /** Taken off the balance for all that is open now. */
  used?: string;
  frozen: boolean;
  prices_per_minute: Partial<Record<Platform, string>>;
}

export interface Phones {
  phones: Phone[];
  platforms: Platform[];
  /** For these it is kept what somebody does in a phone. */
  keeps_data?: Platform[];
  /** These have a home screen, and as many apps as their owner puts on them. Others have one app, and nothing else. */
  whole?: Platform[];
  /** These need no app: one can come later, and the last one can go. A service that does not say it gives no phone without one. */
  without_app?: Platform[];
  /** For these there is a choice, the smallest first. A service that does not say it takes no word about it. */
  sizes?: Partial<Record<Platform, PhoneSize[]>>;
  /** Not there while nobody can say it. */
  credit?: PhoneCredit;
  /** What a phone costs that is made now. */
  new_phone?: Partial<Record<Platform, PhoneCost>>;
  /** All that are open and cost something. Null: there is none. */
  together?: { phones: number; price_per_minute: string; minutes: number } | null;
}

const PLACE = "/api/v1/customer/phones";
const of = (workspace: string, rest = "") => `${PLACE}${rest}?${new URLSearchParams({ workspace_id: workspace })}`;

const api = () => browserApi();
export const listPhones = (workspace: string) => api().get<Phones>(of(workspace));
export const onePhone = (workspace: string, id: string) => api().get<Phone>(of(workspace, `/${id}`));
export const listApps = (workspace: string) => api().get<{ apps: PhoneApp[]; most_bytes: number }>(of(workspace, "/apps"));
/** With an app, which says what kind of phone it is, or without one. */
export const makePhone = (workspace: string, what: { name: string; temporary: boolean; size?: PhoneSize } & (Sent | { platform: Platform })) =>
  api().post<Phone>(PLACE, { workspace_id: workspace, ...what });
export const renamePhone = (workspace: string, id: string, name: string) => api().patch<Phone>(of(workspace, `/${id}`), { name });
/** From its next opening on. */
export const resizePhone = (workspace: string, id: string, size: PhoneSize) => api().patch<Phone>(of(workspace, `/${id}`), { size });
export const deletePhone = (workspace: string, id: string) => api().del<void>(of(workspace, `/${id}`));
export const pausePhone = (workspace: string, id: string) => api().post<void>(of(workspace, `/${id}/pause`));
/** One mail when it begins, while no connected computer can run it. */
export const tellMe = (workspace: string, id: string) => api().post<void>(of(workspace, `/${id}/tell`));
export const bringBack = (workspace: string, id: string) => api().post<Phone>(of(workspace, `/${id}/bring-back`));
export const addApp = (workspace: string, id: string, app: Sent) => api().post<Phone>(of(workspace, `/${id}/apps`), app);
export const removeApp = (workspace: string, id: string, app: string) => api().del<Phone>(of(workspace, `/${id}/apps/${app}`));
export interface Choice {
  /** Open it with this version of what is saved. */
  version?: number;
  /** Do not wait for the Mac that may still save. */
  now?: boolean;
}
/** Opens the phone, or says how to get to the one that is open. */
export const openPhone = (workspace: string, id: string, choice?: Choice) =>
  api().post<DemoState & { id: string; viewer_key: string }>(of(workspace, `/${id}/open`), choice);

// ---- an app from this device ----------------------------------------------

export interface Sent {
  build_id: string;
  artifact: string;
}

/**
 * Sends a file straight to the service that keeps it. The permit is for this one file, and `share`
 * hears how much of it has arrived there, from 0 to 1. After 1 the service still looks into it.
 */
export async function sendApp(workspace: string, file: File, share: (n: number) => void, stop: AbortSignal): Promise<Sent> {
  const { url, permit } = await api().post<{ url: string; permit: string }>(`${PLACE}/apps`, {
    workspace_id: workspace,
    file_name: file.name,
    bytes: file.size,
  });
  return new Promise((done, fails) => {
    if (stop.aborted) return fails(new ApiError(0, "stopped", "stopped"));
    // Not `fetch`: no browser says there how much of a body is on its way.
    const x = new XMLHttpRequest();
    x.open("PUT", url);
    x.setRequestHeader("Authorization", `Bearer ${permit}`);
    x.setRequestHeader("Content-Type", "application/octet-stream");
    x.responseType = "json";
    x.upload.onprogress = (e) => share(e.lengthComputable && e.total ? e.loaded / e.total : 0);
    x.onload = () => {
      const said = (x.response ?? {}) as Partial<Sent> & { error?: string };
      if (x.status === 201 && said.build_id && said.artifact) done({ build_id: said.build_id, artifact: said.artifact });
      else fails(new ApiError(x.status, said.error ?? "failed", ""));
    };
    // The browser says no more than that: the connection, or a file that has changed or gone meanwhile.
    x.onerror = () => fails(new ApiError(0, "transfer_broke_off", ""));
    x.onabort = () => fails(new ApiError(0, "stopped", ""));
    stop.addEventListener("abort", () => x.abort());
    x.send(file);
  });
}

// ---- words ----------------------------------------------------------------

/** The names of the apps on it. A service from before there was a list says one. */
export const namesOn = ({ apps, app }: Pick<Phone, "apps" | "app">): string[] => (apps ? apps.map((a) => a.app) : [app]);

/** What a phone is called by its kind. */
export const KIND: Record<Platform, string> = { android: "Android", ios: "iPhone" };

/** Which file is an app. */
export const TAKES: Record<Platform, string> = {
  android: "For an Android it is a file that ends in .apk.",
  ios: "For an iPhone it is a .zip that a tool has built for ioGrid.",
};

const NO_APP = "We found no app in this file. For Android it ends in .apk, for an iPhone it is a .zip.";
const DAMAGED = "This file is damaged. Build or load it again.";
const TOO_LARGE = "This app is too large.";
const PHONE_IS_FULL = "This phone is full. Take an app off, or make a new phone for this one.";
const BROKE_OFF = "The connection broke. Send it once more.";
const NO_ROOM = "There is no room for one more. Delete a phone that you do not need.";
const NO_FILES = "We cannot take files at the moment. Try again later.";
const CLOSED = "Phones are closed for a moment. Try again later.";

/** For each no of the service one sentence that says what to do. */
const REFUSED: Record<string, string> = {
  wrong_file: NO_APP,
  no_app: NO_APP,
  package_not_an_app: NO_APP,
  app_is_bundle: "This file is made for the Play Store. A phone here needs the .apk.",
  app_for_real_iphone: "This app was built for a real iPhone. Ask your tool to build it “for ioGrid”, it knows the kind.",
  package_damaged: DAMAGED,
  package_ambiguous: DAMAGED,
  package_unsafe_path: DAMAGED,
  package_too_large: TOO_LARGE,
  app_too_large: TOO_LARGE,
  too_large: TOO_LARGE,
  app_wrong_processor: "This app does not fit our phones. Ask your tool to build it “for arm64”.",
  app_needs_newer_android: "This app needs a newer Android than 14, which our phones have.",
  too_many_apps: PHONE_IS_FULL,
  apps_too_large: PHONE_IS_FULL,
  other_phone: "This app is for the other kind of phone.",
  last_app: "This phone needs one app. Bring another one first.",
  app_needed: "This phone needs an app for now. Put yours on it first.",
  transfer_broke_off: BROKE_OFF,
  bad_permit: BROKE_OFF,
  too_many_for_workspace: "You have as many phones open as you can have at a time. Pause one, then this one opens.",
  too_many_starts: "Your phones were started very often today and hardly used. Tomorrow it goes on.",
  too_many_phones: NO_ROOM,
  too_much_kept: NO_ROOM,
  too_much_stored: `${NO_ROOM} What its app took is free 7 days later.`,
  store_full: NO_FILES,
  store_unavailable: NO_FILES,
  owner_or_admin_only: NOT_A_MEMBER,
  saving: "What you did on it is still being saved. A moment.",
  data_unavailable: "We cannot reach what is saved. It is safe. Try again later.",
  data_unreadable: "The phone does not start with what was saved last.",
  no_such_version: "This older state is not there any more.",
  wrong_name: "A name has 1 to 60 signs.",
  wrong_size: "We do not have this size. Take another one.",
  one_size: "An iPhone behind a link has one size. Only an Android can be smaller or larger there.",
  iphone_not_open: "iPhones are not open for your account yet. Android works today.",
  android_not_open: "Android phones are closed for a moment. An iPhone works.",
  switched_off: CLOSED,
  phones_unavailable: CLOSED,
  busy: "Too much is going on right now. Try again in a minute.",
  app_gone: "We do not have the file of this app any more. Bring it again.",
  app_without_name: "The app on this phone does not say what it is called, so no other one can be beside it. Make a new phone for this app.",
  too_many_links: "There are as many links to this app as there can be. End one of them first.",
  one_at_a_time: "Another link is being made right now. Try again in a moment.",
  link_unknown: "This link is not there any more.",
  build_not_ready: "This app is not built yet.",
  workspace_not_found: "This balance is not one of yours. Perhaps you are signed in with another address.",
  phone_temporary: "This phone goes for good when you pause it, so it takes no other app.",
  no_such_app: "This app is not on the phone any more.",
  phone_deleted: "This phone is deleted. Bring it back first.",
  not_found: "This phone is not there any more.",
  unauthenticated: "You are signed out. Load this page again to sign in.",
};

const NO_ANSWER = "We cannot reach ioGrid. Look at your internet, then try again.";
const FAILED = "That did not work. Try it once more.";

export function why(e: unknown): string {
  if (!(e instanceof ApiError)) return NO_ANSWER;
  return REFUSED[e.code] ?? (e.status === 0 ? NO_ANSWER : FAILED);
}
export const wasStopped = (e: unknown) => e instanceof ApiError && e.code === "stopped";

/** `why`: the word of the server, where the page does more with it than to say it. */
export interface Over extends Words {
  why?: string;
}
const say = (title: string, text: string, again = true, why?: string): Over => ({ title, text, again, ...(why && { why }) });

type Its = Partial<Phone>;
const nameOf = (phone?: Its) => phone?.name || "Your phone";
const list = (words: (string | false | undefined)[]) => words.filter(Boolean).join(" ");

/** What a pause keeps, and what not: the next opening starts the phone anew, with what was saved. */
export const STAYS = "Its apps and their files stay, open apps are closed.";

/** Paused here, on the phone's own page, by whoever reads this. */
const HERE = "paused_here";
const paused = (phone: Its | undefined, why: string): Over =>
  say(`${nameOf(phone)} is paused.`, phone?.keeps_data === false ? `Its minutes cost nothing now. ${NOT_KEPT}` : `Its minutes cost nothing now. ${STAYS}`, true, why);
export const isPause = (words: Over) => words.why === "paused" || words.why === HERE;
export const isPausedHere = (words: Over) => words.why === HERE;
export const isUsedUp = (words: Over) => words.why === "no_credit";
/** It was made for one time, and went with the last GRID. */
export const wentWithThem = (words: Over) => words.why === "used_up_and_gone";
export const lacksApp = (words: Over) => words.why === "app_gone";
/** Its Mac had to go, and the phone can go on on another one. */
export const isMoved = (words: Over) => words.why === "moving";
/** It was made for one time, and there is nothing to open any more. */
export const isGone = (words: Over) => words.why === "gone";

/** Before it closes. Which of the two it is only the Mac knows. */
export const ITS_MAC = "Its Mac gets an update, or its owner needs it.";

/** "at least until 25 January": nothing is owed for that time, and nothing is deleted in it. */
function keptUntil(since?: string): string {
  const until = (since ? Date.parse(since) : Date.now()) + KEPT_DAYS * 24 * 60 * 60_000;
  return until > Date.now() ? `at least until ${dayOf(until)}, ` : "";
}
const dayOf = (at: string | number) => new Date(at).toLocaleDateString(undefined, { day: "numeric", month: "long" });

/** It goes on elsewhere, from what was saved last. */
const goesOn = (phone?: Its) => {
  const at = phone?.keeps_data !== false && phone?.data && when(phone.data.saved_at);
  return `${at ? `${nameOf(phone)} was saved ${at}. ` : ""}Open it again${at ? ": its apps and their files are there as they were then" : ""}.`;
};

/** Why a phone does not run, for each reason of the service (docs/adr/0008-phones-that-stay.md). */
export function stopped(reason = "", phone?: Its): Over {
  const name = nameOf(phone);
  const free = "It cost you nothing";
  switch (reason) {
    case "ended_by_visitor":
      return paused(phone, HERE);
    case "paused":
    case "idle": // a program has opened it, and that wants it so
    case "ended_by_maker":
      return paused(phone, "paused");
    case "no_credit":
      return say(
        "Your GRID are used up.",
        phone?.keeps_data === false
          ? `${name} is paused. It opens again as soon as you have GRID.`
          : `${name} is paused. Its apps and their files are kept, ${keptUntil(phone?.storage_unpaid_since)}and that costs nothing.`,
        false,
        "no_credit",
      );
    case "left":
      return say("You lost your place.", `This page was closed for too long while ${name} waited for a Mac. ${free}.`);
    case "device_lost":
      return say("The Mac under it went away.", `That was not your fault. ${goesOn(phone)}`);
    case "moving":
      return say("The Mac under it went away.", `It gets an update, or its owner needs it. ${goesOn(phone)}`, true, "moving");
    case "start_failed":
      return say(`${name} did not open.`, `Its Mac brought no picture in time. ${free}, and your phone is as you left it. If that happens again, ${hasNone(phone) ? "write to us" : "an app on it may not work here"}.`);
    case "no_machine":
      return say("No Mac is free right now.", `None that can run it was free in time. ${free}.`);
    case "no_room":
      return say("There is no room to open it.", `Your apps and the files of your builds take all the room you have. ${free}. The files of a build go 3 days after its end, the app of a deleted phone after 7 days.`);
    case "switched_off":
      return say("Phones are closed for a moment.", `Yours is paused. ${STAYS}`);
    case "app_gone":
      return missing(phone);
    default:
      return say(`${name} has stopped.`, "That was our fault. Open it again.");
  }
}

/** The file of an app is gone. The only one cannot be taken off, and a phone that is no whole one now takes no other. */
function missing(phone: Its = {}): Over {
  const { apps, whole, stays } = phone;
  if (stays === false) return say("An app is missing.", `We do not have the file of ${phone.app ?? "its app"} any more, so ${nameOf(phone)} did not open. It cost you nothing, and it is gone: make a new phone with your app.`, false);
  // The service names none. Where one could not be put on it, that is the one.
  const [one, more] = apps?.length === 1 ? apps : (apps ?? []).filter((a) => a.not_installed);
  const which = one && !more ? one.app : "one of its apps";
  const next = whole === false ? "This phone takes no app at the moment, so make a new one with yours." : "Bring it again, and the phone goes on as it was.";
  return say("An app is missing.", `We do not have the file of ${which} any more. Everything it saved is kept. ${next}`, false, whole === false ? undefined : "app_gone");
}

/** The word of a no to "Open", as the page of the phone says it: the no of a place in line, and not of a mistake. */
export function refusedToOpen(e: unknown, phone?: Its): Over {
  const code = e instanceof ApiError ? e.code : "";
  switch (code) {
    case "busy":
      return say("No Mac is free right now.", "All of them are busy. It cost you nothing.");
    case "switched_off":
    case "phones_unavailable":
      return stopped("switched_off", phone);
    case "no_credit":
      return stopped("no_credit", phone);
    case "iphone_not_open":
      return say("iPhones are not open for your account yet.", "We open them for a few people at a time, because few Macs have the room. Android works today.", false);
    case "app_gone":
      return stopped("app_gone", phone);
    case "not_found":
      return goneOf(phone);
    case "phone_deleted":
      return DELETED;
    default:
      return say(`${nameOf(phone)} does not open.`, why(e));
  }
}

/** How a phone is that was open in another place, and is not any more. */
export function noLonger(p: Phone): Over {
  if (p.state === "deleted") return DELETED;
  const words = ownerOf(p).ended({ reason: p.last?.reason }) as Over;
  return isPause(words) ? paused(p, "paused") : words;
}

// ---- the line --------------------------------------------------------------

const NUMBERS = ["Nobody", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten"];

/** How many wait before him. Undefined: he is next, or nobody knows it. */
export function aheadOf({ machine, place, builds_before }: DemoState): number | undefined {
  // Who stands in line before him and has an order already is in both numbers, so their sum would count him twice.
  const n = Math.max(machine ? 0 : (place ?? 1) - 1, builds_before ?? 0);
  return n > 0 ? n : undefined;
}

/** A phone whose opening waits, and which no computer that is connected can open. */
export const noneCanOpen = (s: DemoState): string => {
  const which = whichCan(s);
  return `${inLine(s)}${which ? ` ${which}.` : ""} It opens by itself when one is there.`;
};

/** What he waits for, as a headline. */
export function inLine(s: DemoState): string {
  if (s.none_can) return `No connected ${s.platform === "android" ? "computer" : "Mac"} can open it right now.`;
  const n = aheadOf(s);
  if (n) return n === 1 ? "One is before you." : `${NUMBERS[n] ?? n} are before you.`;
  return s.machine ? "We wait for a free Mac." : "You are next.";
}

const happens = (s: DemoState, device?: string): string => {
  if (s.state === "waiting") return inLine(s);
  if (device === "booting") return "The phone starts.";
  if (device === "installing") return "Your things go back on it.";
  if (device === "launching" || device === "running" || device === "app_stopped") return "It opens.";
  return "A Mac takes your phone.";
};

// ---- what is saved ----------------------------------------------------------

/** Said wherever somebody could think that his work is safe. */
const NOT_KEPT = "What you do on it is not kept: each time you open it, it starts fresh.";

/** "14:32" */
export const clock = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });

/** "at 14:32", and with the day when that was not today. */
export function when(iso: string): string {
  const at = new Date(iso);
  if (at.toDateString() === new Date().toDateString()) return `at ${clock(iso)}`;
  return `on ${dayOf(iso)} at ${clock(iso)}`;
}

/** Its Mac has gone without a word. Perhaps it comes back in time and saves, perhaps never. */
export const isLost = (phone?: Phone) => phone?.last?.reason === "device_lost" || !!phone?.last?.away;

/** What becomes of the things that somebody does on his phone, in one or two sentences. */
export function saved(phone: Phone): string | undefined {
  const { stays, state, keeps_data, data, trouble } = phone;
  if (!stays) return undefined;
  if (!keeps_data) return data ? "What is saved on it is safe, but we cannot reach it at the moment." : NOT_KEPT;
  const at = data && when(data.saved_at);
  if (state === "running") return `It is saved every five minutes, and when you pause it.${at ? ` Last ${at}.` : ""}`;
  if (state === "saving") {
    if (!isLost(phone)) return "What you did on it is being saved.";
    return `If its Mac comes back in the next minutes, it saves what you did last. ${at ? `If not, the phone opens as it was ${at}.` : "If not, that is lost."}`;
  }
  if (trouble === "unreadable" && at) return `It did not start with what was saved ${at}. Open it, and choose how it goes on.`;
  if (trouble === "other_system") return "The Mac did not fit what is saved on it. Nothing is lost. Try again later.";
  if (trouble) {
    const lost = at ? `It opens as it was ${at}. Anything you did after that is lost` : "Anything you did on it is lost";
    return `${lost}: ${trouble === "too_large" ? tooLarge(phone) : trouble === "cut_off" ? "the Mac stopped before it could save it." : "it could not be saved. That was our fault."}`;
  }
  return at ? `Saved ${at}. ${STAYS}` : "What you do on it is saved.";
}
/** The last save did not work, so what he did since the one before is lost. */
export const losesWork = ({ trouble }: Phone) => !!trouble && trouble !== "other_system" && trouble !== "unreadable";

/** In the list with all of them, before he opens one again and works on. The page about it says why, and what helps. */
export function warnsOf(phone: Phone, credit?: PhoneCredit): string | undefined {
  if (phone.state !== "paused" || !phone.stays) return undefined;
  const { data, trouble } = phone;
  const lack = lacksKeeping(phone, credit);
  return (
    list([
      losesWork(phone) && (data ? "What you did on it last is lost." : "What you did on it is lost."),
      trouble === "unreadable" && "It does not start with what was saved last.",
      lack && `${lack.held ? "Your GRID are held, and none is left" : "You have too few GRID"} to keep what is on it${lack.until ? `: it stays at least until ${lack.until}` : ""}.`,
    ]) || undefined
  );
}

/** An Android phone is saved with its apps, an iPhone without them. */
function tooLarge({ platform, app, apps = [{ id: "", app, build_id: "", artifact: "" }] }: Phone): string {
  const large = "elete large files on it, such as downloads.";
  if (platform !== "android" || hasNone({ apps })) return `there is more on it than we can save. D${large}`;
  if (apps.length < 2) return `there is more on it than we can save, and its app counts too. D${large}`;
  return `there is more on it than we can save, and its apps count too. Take one off that you do not need, or d${large}`;
}

/**
 * What closing the page does: that is no pause. One that a program has opened pauses by itself when nobody touches it for
 * so many seconds (docs/how-to/test-with-an-agent.md).
 */
export const goesOnOpen = (page: string, idle?: number) =>
  `If you only close ${page}, it stays open and goes on costing${idle ? `, until nobody has touched it for ${inMinutes(Math.ceil(idle / 60))}. Then it pauses by itself` : ""}.`;

/** To the owner of a phone. */
export const OWNER: Voice = {
  ...VISITOR,
  waits: "Waiting for a Mac",
  waitsFor: happens,
  installs: "Your things go back on it.",
  opens: "Your phone is opening.",
  end: "Pause",
  brief: "Pause",
  question: { title: "Pause this phone?", text: "Its minutes cost nothing then.", yes: "Pause it" },
  untilWhen: (state, page) => goesOnOpen(`this ${page}`, state?.idle_seconds),
  start: "How far it is",
  starts: "Your phone is opening",
  looks: "One moment.",
  steps: { machine: "A Mac takes your phone", phone: "The phone starts", install: "Your things go back on it", open: "It opens" },
  because: { no_credit: "your GRID are nearly used up" },
  cut: "No connection. Your phone stays open and goes on costing.",
  ending: {
    title: "Pausing the phone",
    now: "We are pausing your phone.",
    noMac: notYet("Your phone is not paused", "its Mac", "it is paused"),
    noService: notYet("Your phone is not paused", "ioGrid", "it is paused"),
  },
  away: away("pause it"),
  ended: ({ reason }) => stopped(reason),
  unknown: paused(undefined, "paused"),
};

/** He has put no app on it. Without a list nobody knows that. */
const hasNone = (phone?: Its) => phone?.apps?.length === 0;
/** The app outlives its phone: he finds it where he makes a new one. */
const ITS_APP = "Its app is still here.";
const whatIsLeft = (phone?: Its) => (hasNone(phone) ? "You can make a new one at any time." : phone ? ITS_APP : "The apps that you have brought are still here.");
/** Said where a temporary phone was, whoever has closed it. */
export const wasTemporary = (it: string, phone?: Its) => `${it} was made for one time and is gone. ${whatIsLeft(phone)}`;
export const goneOf = (phone?: Its) => say("This phone was made for one time and is gone.", whatIsLeft(phone), false, "gone");
export const DELETED = say("This phone is deleted.", "You can bring it back for 7 days, on the page with your phones.", false);
/** A temporary phone goes with its one opening, whatever has ended that. */
export const forGood = (phone?: Its) => `It was made for one time, so it goes for good${hasNone(phone) ? "." : `. ${ITS_APP}`}`;

/** To the owner of this phone, with what pausing does to it. When its Mac has no line, one that is saved can go on elsewhere. */
export function ownerOf(phone?: Phone): Voice {
  if (!phone) return OWNER;
  const goes = hasNone(phone) ? "It gets ready" : (phone.apps?.length ?? 0) > 1 ? "Your apps go on it" : "Your app goes on it";
  const idle = phone.opening?.idle_seconds;
  const its: Partial<Voice> = {
    ...(idle && { cut: `No connection. Your phone stays open and goes on costing, until nobody has touched it for ${inMinutes(Math.ceil(idle / 60))}.` }),
    ...(!phone.last && { installs: `${goes}.`, steps: { ...OWNER.steps, install: goes } }),
    ended: ({ reason }) => stopped(reason, phone),
    unknown: paused(phone, "paused"),
  };
  if (phone.stays)
    return {
      ...OWNER,
      ...its,
      // What its apps have saved stays, so nobody is asked. What is not kept is gone.
      asks: phone.keeps_data ? false : "open",
      question: { ...OWNER.question, title: `Pause ${phone.name}?`, text: list([OWNER.question.text, !phone.keeps_data && NOT_KEPT]) },
      ...(phone.keeps_data && { untilWhen: (state, page) => `${STAYS} ${goesOnOpen(`this ${page}`, state?.idle_seconds ?? idle)}`, away: away("pause it and open it on another Mac, as it was saved last") }),
    };
  return {
    ...OWNER,
    ...its,
    question: { ...OWNER.question, title: `Pause ${phone.name}?`, text: forGood(phone) },
    ended: ({ reason }) => {
      const words = stopped(reason, phone);
      if (reason === "app_gone") return words; // its app is not here either
      if (isPause(words)) return goneOf(phone);
      const why = isMoved(words) ? "It gets an update, or its owner needs it. " : "";
      return say(words.title, why + wasTemporary("This phone", phone), false, isUsedUp(words) ? "used_up_and_gone" : "gone");
    },
    unknown: goneOf(phone),
  };
}

// ---- GRID -----------------------------------------------------------------

const units = (s: string | undefined) => (s && /^-?\d+$/.test(s) ? BigInt(s) : 0n);

/** Fewer minutes than this are little. */
export const LITTLE = 30n;

/** "3 minutes" */
export const inMinutes = (n: number | bigint) => `${n.toLocaleString("en-US")} ${String(n) === "1" ? "minute" : "minutes"}`;

/** "13 minutes", "17 hours", "12 days without a pause". Nobody says further ahead than 90 days. */
export function howLong(minutes: number | bigint): string {
  const n = BigInt(minutes);
  if (n < 120n) return inMinutes(n);
  if (n < 48n * 60n) return `${n / 60n} hours`;
  return `${n < 90n * 24n * 60n ? "" : "at least "}${n / (24n * 60n)} days without a pause`;
}

/** The same on the page of an open phone: "7 full days". */
export function forHowLong(minutes: number): string {
  if (minutes < 90) return inMinutes(minutes);
  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)} ${minutes < 120 ? "hour" : "hours"}`;
  const days = Math.floor(minutes / (24 * 60));
  return days === 1 ? "a full day" : `${days < 90 ? "" : "at least "}${days} full days`;
}

/** The price of its next minute. */
const priceNow = (cost: PhoneCost) => (cost.first_minutes_left > 0 ? cost.price_per_minute : cost.low_price_per_minute);

/** "until 14:05", "until tomorrow at 14:05" */
function until(iso: string): string {
  const today = new Date(iso).toDateString() === new Date().toDateString();
  return `until ${today ? "" : "tomorrow at "}${clock(iso)}`;
}

/** What a minute of a phone costs, now and later, without the last full stop. */
export function minutePrice(cost: PhoneCost): string {
  const { price_per_minute, low_price_per_minute, first_minutes, first_minutes_left: left, day_ends_at } = cost;
  const [first, low] = [formatGrid(price_per_minute), formatGrid(low_price_per_minute)];
  if (cost.free) return "It runs on your own Mac, so its minutes cost nothing";
  if (first === low) return `${first} for each started minute`;
  if (!day_ends_at) return `${first} a minute for the first ${first_minutes} minutes of a day, then ${low} a minute`;
  if (left > 0) return `${first} a minute for ${left} more ${left === 1 ? "minute" : "minutes"}, then ${low} a minute ${until(day_ends_at)}`;
  return `${low} a minute ${until(day_ends_at)}. Then its next day begins, with ${first_minutes} minutes at ${first}`;
}

const DAY = 24 * 60;
/** What it costs to be open for so many minutes of a day that has not begun. */
export const costOfDay = (cost: PhoneCost, minutes: number): bigint => {
  const first = Math.min(minutes, cost.first_minutes);
  return units(cost.price_per_minute) * BigInt(first) + units(cost.low_price_per_minute) * BigInt(minutes - first);
};
/** "24.2": more than that no day costs, also when the phone is never paused. */
export const mostOfDay = (cost: PhoneCost) => short(costOfDay(cost, DAY));
const plain = (nano: string) => short(units(nano));

/** Beside what it has cost: what the next minutes cost. */
export function nextMinutes(cost: PhoneCost): string {
  const [first, low] = [plain(cost.price_per_minute), plain(cost.low_price_per_minute)];
  if (cost.free) return "It runs on your own Mac: 0 a minute.";
  if (first === low) return `${first} a minute.`;
  const left = cost.first_minutes_left;
  const now = !cost.day_ends_at
    ? `${first} a minute for the first ${cost.first_minutes} minutes of a day, then ${low}.`
    : left > 0
      ? `${first} a minute for ${left} more ${left === 1 ? "minute" : "minutes"}, then ${low}.`
      : `Now ${low} a minute, ${until(cost.day_ends_at)}.`;
  return `${now} Never more than ${mostOfDay(cost)} a day.`;
}

/** Under the price of this minute, "−0.5 a minute": how long it is that, and what comes then. */
export function howLongSo(cost: PhoneCost): string {
  const { first_minutes: all, first_minutes_left: left, day_ends_at: ends } = cost;
  const [first, low] = [plain(cost.price_per_minute), plain(cost.low_price_per_minute)];
  if (cost.free || first === low || !ends) return `${minutePrice(cost)}.`;
  if (left > 0) return `For ${left} more ${left === 1 ? "minute" : "minutes"}, then ${low}.`;
  return `${capital(until(ends))}. Then ${all} minutes at ${first}.`;
}
const capital = (text: string) => text[0]!.toUpperCase() + text.slice(1);

/** Before a phone is made or opened: the whole price, but for what stands apart from it ("Never more than 24.2 a day."). `cents`: of the first price. */
export function firstMinutes(cost: PhoneCost, cents?: string): string {
  const [first, low] = [plain(cost.price_per_minute), plain(cost.low_price_per_minute)];
  const money = cents ? ` (${cents})` : "";
  return first === low ? `${first} GRID${money} a minute.` : `${first} GRID${money} a minute for the first ${cost.first_minutes} minutes of a day, then ${low}.`;
}

/** What is saved costs also while the phone is paused. Undefined: nothing, or nobody can say it. */
export const keepingOne = (cost?: PhoneCost): string | undefined =>
  cost && units(cost.gb_day) > 0n ? `Keeping what is on it costs ${plain(cost.gb_day)} GRID a day for each GB, open or paused.` : undefined;

/** What it costs to keep what is saved on a phone, open or paused. Undefined: nothing, or nobody can say it. */
export function keepingCosts(phone: Phone, credit?: PhoneCredit): string | undefined {
  const { cost } = phone;
  if (phone.state === "deleted" || !cost || units(cost.storage_per_day) <= 0n) return undefined;
  const price = `${formatGrid(cost.storage_per_day)} a day for ${cost.storage_gb} GB`;
  const lack = lacksKeeping(phone, credit);
  if (!lack) return `Keeping what is saved on it costs ${price}, also while it is paused.`;
  const why = lack.held ? "Your GRID are held for what is open now, and none is left to keep what is saved on it" : "You have too few GRID to keep what is saved on it";
  const kept = lack.until ? `Nothing is deleted: we keep it at least until ${lack.until}.` : "It is still there: buy GRID to keep it.";
  return `${why} (${price}). ${kept}`;
}

/** Nobody pays for keeping what is saved on it. `held`: he has the GRID, and they are held for what is open. `until`: a day, while that is to come. */
function lacksKeeping({ cost, storage_unpaid_since: since }: Phone, credit?: PhoneCredit): { held: boolean; until?: string } | undefined {
  const day = units(cost?.storage_per_day);
  // With GRID there again it is paid within minutes: then nothing is missing.
  if (!since || day <= 0n || (credit && units(credit.available) >= day)) return undefined;
  const until = Date.parse(since) + KEPT_DAYS * 24 * 60 * 60_000;
  return { held: !!credit && units(credit.balance) >= day, until: until > Date.now() ? dayOf(until) : undefined };
}

/** What the GRID of a workspace are for a phone. Undefined: nobody can say it now. */
export function lasts(
  credit: PhoneCredit | undefined,
  platform: Platform,
  cost?: PhoneCost,
): Lasts | undefined {
  const price = cost ? units(priceNow(cost)) : units(credit?.prices_per_minute?.[platform]);
  if (!credit || price <= 0n) return undefined;
  const balance = units(credit.balance);
  const minutes = cost ? BigInt(cost.minutes) : balance > 0n ? balance / price : 0n;
  const none = !cost?.free && units(credit.available) < price;
  return { price: price.toString(), minutes, none, held: none && balance >= price, little: !cost?.free && minutes < LITTLE };
}

/** He has to buy GRID before he can open this phone. One on its low price needs fewer than another, and one on his own Mac none. */
export const needsTokens = ({ state, platform, cost }: Phone, credit: PhoneCredit | undefined): boolean =>
  state !== "running" && (!!credit?.frozen || !!lasts(credit, platform, cost)?.none);

/** He can open one of them with the GRID that he has. */
export const opensOne = ({ phones, credit }: Phones): boolean =>
  credit !== undefined && phones.some((p) => p.state !== "deleted" && !needsTokens(p, credit));

interface Lasts {
  /** Of the next minute. */
  price: string;
  minutes: bigint;
  /** Not enough for another minute. */
  none: boolean;
  /** Not enough, because they are held for something else. */
  held: boolean;
  little: boolean;
}

function has({ balance, frozen }: PhoneCredit, minutes: bigint, time: (n: bigint) => string = inMinutes): string {
  if (frozen) return "Your GRID cannot be used right now.";
  return minutes > 0n ? `You have ${formatGrid(balance)} for phones, enough for ${time(minutes)}.` : "You have no GRID for phones.";
}

/** What is there for a phone alone. */
export function enough(credit: PhoneCredit | undefined, platform: Platform, cost?: PhoneCost): string | undefined {
  const tokens = lasts(credit, platform, cost);
  if (cost?.free) return `${minutePrice(cost)}.`;
  return tokens && has(credit!, tokens.minutes, cost && howLong);
}

/**
 * Phones that are open at the same time use the same GRID. So one sentence is for all of them: next to each
 * of two phones its own "enough for 13 minutes" promises twice what there is. Undefined: fewer than two are
 * open, or nobody can say it now. sum is what the server says of them; an older one says nothing.
 */
export function together(phones: Phone[], credit: PhoneCredit | undefined, sum?: Phones["together"]): { text: string; little: boolean } | undefined {
  if (credit && sum !== undefined) {
    if (!sum || sum.phones < 2) return undefined;
    const now = `${howMany(sum.phones)} phones are open: together ${formatGrid(sum.price_per_minute)} a minute now.`;
    return { text: `${now} ${has(credit, BigInt(sum.minutes), howLong)}`, little: BigInt(sum.minutes) < LITTLE };
  }
  const prices = phones.filter((p) => p.state === "running").map((p) => units(credit?.prices_per_minute?.[p.platform]));
  if (!credit || prices.length < 2 || prices.some((p) => p <= 0n)) return undefined;
  const price = prices.reduce((sum, p) => sum + p, 0n);
  const minutes = units(credit.balance) > 0n ? units(credit.balance) / price : 0n;
  return { text: `${howMany(prices.length)} phones are open: together ${formatGrid(price.toString())} a minute. ${has(credit, minutes, howLong)}`, little: minutes < LITTLE };
}

const howMany = (n: number) => NUMBERS[n] ?? n;

/** What an open phone has used since its first picture. Undefined: there is none yet, or nobody can say it now. */
export function usedSoFar(phone: Phone, credit: PhoneCredit | undefined, now = Date.now()): { minutes: bigint; tokens: string } | undefined {
  if (phone.cost) {
    const { used_minutes, used, free } = phone.cost;
    return used_minutes && used && !free ? { minutes: BigInt(used_minutes), tokens: used } : undefined;
  }
  const price = units(credit?.prices_per_minute?.[phone.platform]);
  const since = Date.parse(phone.opening?.picture_at ?? "");
  if (price <= 0n || Number.isNaN(since)) return undefined;
  let minutes = BigInt(Math.max(1, Math.ceil((now - since) / 60_000)));
  // The clock of this device may be wrong. More than what is taken off for all that is open it cannot be.
  const most = units(credit?.used) / price;
  if (most > 0n && minutes > most) minutes = most;
  return { minutes, tokens: (minutes * price).toString() };
}

export const billingOf = (workspace: string) => `/balance?${new URLSearchParams({ workspace })}` as const;
export const phonesOf = (workspace: string) => `/phones?${new URLSearchParams({ workspace })}` as const;
/** Where he makes a new one, with the app of the one that is gone. */
export function newOf(workspace: string, phone?: Phone): string {
  const apps = phone?.apps ?? [];
  const its: Record<string, string> = apps.length === 1 ? { build: apps[0]!.build_id, file: apps[0]!.artifact } : {};
  return `/phones/new?${new URLSearchParams({ ...its, workspace })}`;
}
/** The page about one phone: what is on it, what it keeps, its name. Not the phone itself. */
export const aboutOf = (workspace: string, id: string) => `/phones/${id}?${new URLSearchParams({ workspace })}` as const;
export const homeOf = (workspace: string) => `/home?${new URLSearchParams({ workspace })}` as const;

// ---- the phone's own page ---------------------------------------------------

const BEGINS = "iogrid-phone-begins";

/** The start of the name of a window with a phone: own-window.ts knows it by that. */
const windowOf = (id: string) => `iogrid-phone-${id}`;
const addressOf = (workspace: string, id: string) => `/phone/${id}?${new URLSearchParams({ workspace })}`;

/** On its page, once: he has just pressed "Open". Whoever only has the address opens nothing by that. */
export function takeBegins(id: string): boolean {
  try {
    const begins = sessionStorage.getItem(BEGINS) === id;
    sessionStorage.removeItem(BEGINS);
    return begins;
  } catch {
    return false;
  }
}

/** In a tab: he has paid for this phone, and it opens when that has arrived (lib/pay-and-open.ts). */
export const PAID = "iogrid-phone-is-paid";

const PAUSES = "iogrid-phone-pauses";

/** On the page with all phones, before it pauses one. */
export function pausesHere(id: string): void {
  try {
    localStorage.setItem(PAUSES, id);
  } catch {
    // Then the phone's window stays, and says that it is paused.
  }
}

/** On the page of a phone, once: it was paused on the other page in this same browser. */
export function wasPausedHere(id: string): boolean {
  try {
    const here = localStorage.getItem(PAUSES) === id;
    if (here) localStorage.removeItem(PAUSES);
    return here;
  } catch {
    return false;
  }
}

/**
 * Leads to the page of a phone, which opens it. Only in a click: on a computer it gets a window of its own.
 * False: it comes in this tab, so this page goes.
 */
export function goToPhone(workspace: string, id: string, runs: boolean, shape: (name: string) => Window | null): boolean {
  const address = addressOf(workspace, id);
  const mark = (there: Window) => {
    try {
      there.sessionStorage.setItem(BEGINS, id);
    } catch {
      // Then he presses "Open" there once more.
    }
  };
  const own = isPhone() ? null : shape(windowOf(id));
  if (!own || own.closed) {
    mark(window);
    window.location.assign(address);
    return false;
  }
  let there = "";
  try {
    there = own.location.pathname;
  } catch {
    // It has gone to another website.
  }
  if (!runs || there !== `/phone/${id}`) {
    mark(own);
    own.location.replace(address);
  }
  try {
    sessionStorage.removeItem(PAID); // its window has that now: this tab does not open it a second time
  } catch {
    // Nothing was kept.
  }
  own.focus();
  return true;
}
