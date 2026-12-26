import { KEPT_DAYS } from "@/content/products";
import { ApiError, browserApi } from "@/lib/api";
import { isPhone } from "@/lib/demo/calls";
import type { DemoState } from "@/lib/demo/protocol";
import type { Voice } from "@/lib/demo/voice";
import { VISITOR, away, notYet } from "@/lib/demo/voice";
import type { Words } from "@/lib/demo/words";
import { formatGrid } from "@/lib/grid";
import type { Platform } from "@/lib/platform";

/** The phones in the browser that belong to a workspace (docs/adr/0008-phones-that-stay.md). */

export interface Phone {
  id: string;
  name: string;
  app: string;
  platform: Platform;
  /** False: it is gone after it was open once. */
  stays: boolean;
  /** saving: it is closed, and the Mac still saves what was done in it. */
  state: "paused" | "running" | "saving" | "deleted";
  /** While it runs. */
  opening?: DemoState & { number: number; picture_at?: string };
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
  /** All that are on it, the oldest first. `app` is the first of them. */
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
export const makePhone = (workspace: string, what: { build_id: string; artifact: string; name: string; temporary: boolean }) =>
  api().post<Phone>(PLACE, { workspace_id: workspace, ...what });
export const renamePhone = (workspace: string, id: string, name: string) => api().patch<Phone>(of(workspace, `/${id}`), { name });
export const deletePhone = (workspace: string, id: string) => api().del<void>(of(workspace, `/${id}`));
export const pausePhone = (workspace: string, id: string) => api().post<void>(of(workspace, `/${id}/pause`));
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

/** Which file is an app. */
export const TAKES: Record<Platform | "both", string> = {
  both: "An Android app (.apk), or an iPhone app for the simulator (.zip).",
  android: "An Android app (.apk).",
  ios: "An iPhone app for the simulator (.zip).",
};

/** For each no of the service one sentence that says what to do. */
const REFUSED: Record<string, string> = {
  wrong_file: "Choose an Android app (a file that ends with .apk), or an iPhone app for the simulator (.zip).",
  app_is_bundle: "This file (.aab) is for the Play Store. A phone in the browser needs the .apk.",
  app_for_real_iphone: "This package is for real iPhones. A phone in the browser needs the simulator version.",
  no_app: "We found no app in this file. For Android it is the whole .apk. For an iPhone it is a .zip that holds the app for the simulator, such as Shop.app.",
  package_not_an_app: "We found no app in this file. For Android it is the whole .apk. For an iPhone it is a .zip that holds the app for the simulator, such as Shop.app.",
  package_damaged: "This file is damaged. Build or download it again.",
  package_ambiguous: "This file is packed in a way that can be read in two ways. Pack it again.",
  package_unsafe_path: "This file has entries that lead out of the app. Pack only the app itself.",
  package_too_large: "This app is too large once it is unpacked.",
  app_too_large: "This file is too large.",
  app_wrong_processor: "This app does not fit the processor of our phones. Build it for arm64-v8a, or for all processors.",
  app_needs_newer_android: "This app needs a newer Android than 14, which our phones have.",
  too_much_stored: "Your apps take up all the room you have. Delete a phone that you do not need: its room comes back 7 days later.",
  store_full: "We cannot keep files at the moment. Please try again later.",
  store_unavailable: "We cannot keep files at the moment. Please try again later.",
  too_large: "This file is too large.",
  transfer_broke_off: "The connection broke while the file was on its way. Please try again.",
  bad_permit: "That took too long, so we did not take the file. Please try again.",
  iphone_not_open: "iPhones are not open for your workspace yet. Android phones are.",
  android_not_open: "Android phones are switched off at the moment. An iPhone app for the simulator (.zip) works.",
  switched_off: "Phones are switched off at the moment. Please try again later.",
  phones_unavailable: "Phones are switched off at the moment. Please try again later.",
  busy: "Too much is going on at the moment. Please try again in a minute.",
  too_many_for_workspace: "You have as many phones open as you can at a time, so that others get one too. Pause one, then open this one.",
  too_many_starts: "Your phones were started too often today without being used. Please try again tomorrow.",
  too_many_phones: "You have too many phones. Delete one first.",
  owner_or_admin_only: "Only an owner or admin of this workspace uses its phones, because they cost tokens. Ask one of them.",
  wrong_name: "A name has 1 to 60 characters.",
  app_gone: "This app is not here any more: the files of a build go 3 days after its end. Choose another one, or send its file.",
  app_without_name: "The app of this phone does not say what it is called, so no other one can be beside it. Make a new phone for this app.",
  other_phone: "This app is for the other kind of phone. An iPhone takes apps for the iPhone, an Android phone those for Android.",
  too_many_apps: "This phone is full: it can have 20 apps. Remove one first.",
  apps_too_large: "This phone is full: together its apps can have 150 MB. Remove one first, or make a new phone for this app.",
  phone_temporary: "A temporary phone takes no other app, for it is gone after it was open once. Make a phone that stays.",
  last_app: "It is the only app of this phone. Add another one first, or delete the phone.",
  no_such_app: "This app is not on the phone any more.",
  phone_deleted: "This phone is deleted. Bring it back first.",
  not_found: "This phone does not exist any more.",
  saving: "What you did in this phone is still being saved. Try again in a minute.",
  data_unavailable: "We cannot reach what is saved in this phone at the moment. It is safe. Please try again later.",
  data_unreadable: "The phone does not start with what was saved last.",
  no_such_version: "That is not there any more. Load this page again.",
  too_much_kept: "There is too much saved in your phones. Delete a phone that you do not need, then try again.",
  unauthenticated: "You are signed out. Load this page again to sign in.",
};

const NO_ANSWER = "We could not reach our service. Check your connection, then try again.";
const FAILED = "That did not work. Please try again in a minute.";

export function why(e: unknown): string {
  if (!(e instanceof ApiError)) return NO_ANSWER;
  return REFUSED[e.code] ?? (e.status === 0 ? NO_ANSWER : FAILED);
}
export const wasStopped = (e: unknown) => e instanceof ApiError && e.code === "stopped";

const say = (title: string, text: string, again = true): Words => ({ title, text, again });

export const PAUSED = say("Your phone is paused.", "It uses no tokens now, and it is there when you want it again.");
export const NO_TOKENS = say("Your tokens are used up.", "So your phone is paused. It is there again as soon as you have tokens.", false);

/** The same, and not in the phone's own page: on the page with all phones, or on another device. */
const PAUSED_THERE = say(PAUSED.title, PAUSED.text);

/** For each reason with which a phone stops. */
const STOPPED: Record<string, Words> = {
  paused: PAUSED_THERE,
  ended_by_visitor: PAUSED,
  ended_by_maker: PAUSED_THERE,
  no_credit: NO_TOKENS,
  left: say("Your phone did not start.", "It was waiting for a free machine, and this page was gone for too long. Open it again, and stay on this page until the app is there."),
  device_lost: say("The machine stopped responding.", "We lost contact with the machine that had your phone. That was not your fault. Please open it again."),
  start_failed: say("The app did not start.", "It took too long for a picture to appear. You can open the phone again. If it keeps happening, the app may not work on this phone."),
  no_room: say("There is no room to open it.", "Your apps and the files of your builds take up all the room you have. It cost you nothing. Files of a build go 3 days after its end, and the app of a deleted phone after 7 days."),
  no_machine: say("No machine was free.", "All our machines were busy for a long time. It cost you nothing. Please try again later."),
  switched_off: say("Phones are switched off at the moment.", "Yours is paused. Please try again later."),
  moving: say("The machine of your phone gets an update.", "So your phone was closed. Please open it again: it comes up on another one."),
};
/** The file of an app is gone. The only one cannot be removed, and a phone that is no whole one now takes no other. */
function missing({ apps, whole, stays }: Partial<Phone> = {}): Words {
  if (stays === false) return say("Its app is missing.", "We do not have its file any more, so your phone did not start. It cost you nothing. It was temporary and is gone: make a new phone with your app.", false);
  const only = apps?.length === 1;
  const next =
    whole === false
      ? "This phone takes no app at the moment, so make a new one with yours. What is saved in this one stays."
      : only
        ? "Add the app again on the page with all your phones, and it goes on as it was. You do not need a new phone."
        : "Its card on the page with all your phones says which app that is. Add it there again, and it goes on as it was. Or remove it: you do not need a new phone.";
  return say(only ? "Its app is missing." : "One of its apps is missing.", `We do not have its file any more, so your phone did not start. It cost you nothing. ${next}`, false);
}
export const stopped = (reason = "", phone?: Phone): Words =>
  reason === "app_gone" ? missing(phone) : (STOPPED[reason] ?? say("Your phone has stopped.", "Something went wrong on our side. Please open it again."));
export const isPause = (words: Words) => words.title === PAUSED.title;

/** How a phone is that was open in another place, and is not any more. */
export function noLonger(p: Phone): Words {
  if (p.state === "deleted") return DELETED;
  const words = ownerOf(p).ended({ reason: p.last?.reason });
  return isPause(words) ? PAUSED_THERE : words;
}

// ---- what is saved ----------------------------------------------------------

/** Said wherever somebody could think that his work is safe. */
const NOT_KEPT = "What you do in it is not saved: each time you open it, its app starts fresh.";

/** "14:32" */
export const clock = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });

/** "at 14:32", and with the day when that was not today. */
export function when(iso: string): string {
  const at = new Date(iso);
  if (at.toDateString() === new Date().toDateString()) return `at ${clock(iso)}`;
  return `on ${at.toLocaleDateString(undefined, { day: "numeric", month: "long" })} at ${clock(iso)}`;
}

/** Its Mac has gone without a word. Perhaps it comes back in time and saves, perhaps never. */
export const isLost = (phone?: Phone) => phone?.last?.reason === "device_lost" || !!phone?.last?.away;

/** What becomes of the things that somebody does in his phone, in one or two sentences. */
export function saved(phone: Phone): string | undefined {
  const { stays, state, keeps_data, data, trouble } = phone;
  if (!stays) return undefined;
  if (!keeps_data) return data ? "What is saved in it is safe, but we cannot reach it at the moment." : NOT_KEPT;
  const at = data && when(data.saved_at);
  if (state === "running") return `What you do in it is saved every five minutes, and when you pause it.${at ? ` Saved last ${at}.` : ""}`;
  if (state === "saving") {
    if (!isLost(phone)) return "What you did in it is being saved.";
    return `If its machine comes back in the next minutes, it saves what you did last. ${at ? `If not, the phone opens as it was ${at}.` : "If not, that is lost."}`;
  }
  if (trouble === "unreadable" && at) return `It did not start with what was saved ${at}. Open it, and choose how it goes on.`;
  if (trouble === "other_system") return "The machine did not fit what is saved in it. Nothing is lost. Please try again later.";
  if (trouble) {
    const lost = at ? `It opens as it was ${at}. Anything you did after that is lost` : "Anything you did in it is lost";
    return `${lost}: ${trouble === "too_large" ? tooLarge(phone) : trouble === "cut_off" ? "the machine stopped before it could save it." : "it could not be saved. That was our fault."}`;
  }
  return at ? `Saved ${at}. It opens as you left it.` : "What you do in it is saved.";
}
/** An Android phone is saved with its apps, an iPhone without them. */
function tooLarge({ platform, apps = [] }: Phone): string {
  const large = "elete large files in it, such as downloads.";
  if (platform !== "android") return `there is more in it than we can save. D${large}`;
  if (apps.length < 2) return `there is more in it than we can save, and its app counts too. D${large}`;
  return `there is more in it than we can save, and its apps count too. Remove one that you do not need, or d${large}`;
}

/** To the owner of a phone. */
export const OWNER: Voice = {
  ...VISITOR,
  end: "Pause the phone",
  question: { title: "Pause the phone?", text: "It uses no tokens then.", yes: "Pause it" },
  untilWhen: (_, page) => `If you only close this ${page}, the phone goes on, and goes on using tokens.`,
  start: "Start of the phone",
  starts: "Your phone is starting",
  looks: "We are looking for your phone.",
  opens: "Your phone is opening.",
  steps: { open: "Phone opens" },
  because: { no_credit: "your tokens are nearly used up" },
  cut: "No connection. Your phone goes on and uses tokens.",
  ending: {
    title: "Pausing the phone",
    now: "We are pausing your phone.",
    noMac: notYet("Your phone is not paused", "its Mac", "it is paused"),
    noService: notYet("Your phone is not paused", "our service", "it is paused"),
  },
  away: away("pause it"),
  ended: ({ reason }) => stopped(reason),
  unknown: PAUSED_THERE,
};

/** The app outlives its phone: he finds it where he makes a new one. */
const ITS_APP = "Its app is still here.";
/** Said where a temporary phone was, whoever has closed it. */
export const wasTemporary = (it: string) => `${it} was temporary and is gone. ${ITS_APP}`;
export const GONE = say("This phone was temporary and is gone.", ITS_APP, false);
export const DELETED = say("This phone is deleted.", "You can bring it back for 7 days, on the page with all your phones.", false);
/** A temporary phone goes with its one opening, whatever has ended that. */
export const FOR_GOOD = `It is temporary, so it goes for good. ${ITS_APP}`;

/** To the owner of this phone, with what pausing does to it. When its Mac has no line, one that is saved can go on elsewhere. */
export function ownerOf(phone?: Phone): Voice {
  if (!phone) return OWNER;
  const its: Partial<Voice> = {
    ...((phone.apps?.length ?? 0) > 1 && { installs: "Your apps are being installed.", steps: { ...OWNER.steps, install: "Apps install" } }),
    ended: ({ reason }) => stopped(reason, phone),
  };
  if (phone.stays)
    return {
      ...OWNER,
      ...its,
      question: { ...OWNER.question, text: `${OWNER.question.text} ${phone.keeps_data ? "What you did in it is saved." : NOT_KEPT}` },
      ...(phone.keeps_data && { away: away("pause it and open it on another machine, as it was saved last") }),
    };
  return {
    ...OWNER,
    ...its,
    question: { ...OWNER.question, text: `It uses no tokens then. ${FOR_GOOD}` },
    ended: ({ reason }) => {
      const words = stopped(reason, phone);
      if (reason === "app_gone") return words; // its app is not here either
      return isPause(words) ? GONE : say(words.title, wasTemporary("This phone"), false);
    },
    unknown: GONE,
  };
}

// ---- tokens ---------------------------------------------------------------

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

/** What it costs to be open for so many minutes of a day that has not begun. */
function costOfDay(cost: PhoneCost, minutes: number): string {
  const first = Math.min(minutes, cost.first_minutes);
  return formatGrid((units(cost.price_per_minute) * BigInt(first) + units(cost.low_price_per_minute) * BigInt(minutes - first)).toString());
}

/** What a new phone will cost, for whoever has none yet. Undefined: nobody can say it. */
export function newPrice(costs: Phones["new_phone"], platforms: Platform[], keeps: boolean): string | undefined {
  const each = platforms.map((p) => costs?.[p]);
  if (!each.every((c) => c !== undefined) || !each[0]) return undefined;
  const one = each[0];
  const texts = each.map(minutePrice);
  const same = new Set(texts).size === 1;
  const open = same ? `it costs ${texts[0]}` : platforms.map((p, i) => `${p === "ios" ? "an iPhone" : "an Android phone"} costs ${texts[i]}`).join(", and ");
  const example =
    same && one.price_per_minute !== one.low_price_per_minute
      ? ` One hour a day is ${costOfDay(one, 60)}, and never closed it is ${costOfDay(one, 24 * 60)} a day.`
      : "";
  const kept = keeps && units(one.gb_day) > 0n;
  const paused = kept ? `What is saved in it costs ${formatGrid(one.gb_day)} a day for each started GB, open or paused.` : "Paused, it costs nothing.";
  return `While it is open, ${open}.${example} ${paused}`;
}

/** What it costs to keep what is saved in a phone, open or paused. Undefined: nothing, or nobody can say it. */
export function keepingCosts(phone: Phone, credit?: PhoneCredit): string | undefined {
  const { cost, storage_unpaid_since: since } = phone;
  const day = units(cost?.storage_per_day);
  if (phone.state === "deleted" || !cost || day <= 0n) return undefined;
  const price = `${formatGrid(cost.storage_per_day)} a day for ${cost.storage_gb} GB`;
  // With tokens there again it is paid within minutes: then nothing is missing.
  if (!since || (credit && units(credit.available) >= day)) return `Keeping what is saved in it costs ${price}, also while it is paused.`;
  const why =
    credit && units(credit.balance) >= day
      ? "Your tokens are held for what is open now, and none is left to keep what is saved in it"
      : "You have too few tokens to keep what is saved in it";
  const until = Date.parse(since) + KEPT_DAYS * 24 * 60 * 60_000;
  const kept =
    until > Date.now()
      ? `Nothing is deleted: we keep it at least until ${new Date(until).toLocaleDateString(undefined, { day: "numeric", month: "long" })}.`
      : "It is still there: buy tokens to keep it.";
  return `${why} (${price}). ${kept}`;
}

/** What the tokens of a workspace are for a phone. Undefined: nobody can say it now. */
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

/** He has to buy tokens before he can open this phone. One on its low price needs fewer than another, and one on his own Mac none. */
export const needsTokens = ({ state, platform, cost }: Phone, credit: PhoneCredit | undefined): boolean =>
  state !== "running" && (!!credit?.frozen || !!lasts(credit, platform, cost)?.none);

/** He can open one of them with the tokens that he has. */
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
  if (frozen) return "Your tokens cannot be used right now.";
  return minutes > 0n ? `You have ${formatGrid(balance)} for phones, enough for ${time(minutes)}.` : "You have no tokens for phones left.";
}

/** What is there for a phone alone. */
export function enough(credit: PhoneCredit | undefined, platform: Platform, cost?: PhoneCost): string | undefined {
  const tokens = lasts(credit, platform, cost);
  if (cost?.free) return `${minutePrice(cost)}.`;
  return tokens && has(credit!, tokens.minutes, cost && howLong);
}

/**
 * Phones that are open at the same time use the same tokens. So one sentence is for all of them: next to each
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
  return { text: `${howMany(prices.length)} phones are open: together ${formatGrid(price.toString())} a minute. ${has(credit, minutes)}`, little: minutes < LITTLE };
}

const howMany = (n: number) => ["Two", "Three", "Four"][n - 2] ?? n;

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

export const billingOf = (workspace: string) => `/customer/billing?${new URLSearchParams({ workspace })}` as const;
export const phonesOf = (workspace: string) => `/customer/phones?${new URLSearchParams({ workspace })}` as const;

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

/** Leads to the page of a phone, which opens it. Only in a click: on a computer it gets a window of its own. */
export function goToPhone(workspace: string, id: string, runs: boolean, shape: (name: string) => Window | null): void {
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
    return;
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
  own.focus();
}
