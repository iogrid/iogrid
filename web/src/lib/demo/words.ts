import { platformOf, type Platform } from "@/lib/platform";

import type { Step } from "./progress";
import type { DemoState } from "./protocol";

/** What the page says. One place, so that each word of the server has a sentence. */
export interface Words {
  title: string;
  text: string;
  /** Starting again can help. */
  again: boolean;
}

const say = (title: string, text: string, again = true): Words => ({ title, text, again });

const nobody = (time: string) =>
  `It closed because nobody touched it for ${time}. That frees the machine for the next person. When you start again, you get a fresh phone.`;

/** For each reason with which a demo ends (ADR 0006). */
export const REASONS: Record<string, Words> = {
  ended_by_visitor: say("You have ended the demo.", "The machine is being deleted, along with everything you typed."),
  ended_by_maker: say("This demo has been ended.", "The app's maker has ended it. The machine is being deleted, along with everything you typed."),
  left: say("The demo has ended.", "You were away for too long, or your connection was lost. Please start again, and stay on this page until the app is ready."),
  idle: say("The demo has ended.", nobody("a while")),
  time_over: say("Time is up.", "This demo had a set end. The machine is being deleted, along with everything you typed."),
  no_credit: say("This phone is not paid for any more.", "The app's maker pays for the phone, and there is no credit for it at the moment. Please tell the person who gave you the link."),
  device_lost: say("The machine stopped responding.", "We lost contact with the Mac that was running the app. That was not your fault. Please start again."),
  start_failed: say("The app did not start.", "It took too long for a picture to appear. You can start again. If it keeps happening, tell the person who gave you the link."),
  no_machine: say("No Mac was free.", "All our Macs were busy for a long time. This start does not count. Please try again later."),
  link_ended: say("This link has been closed.", "The app's maker has closed it. Ask for a new one.", false),
  switched_off: say("Demos are switched off at the moment.", "This is not because of your link. Please try again later."),
  interrupted: say("The demo was interrupted.", "Something went wrong on our side. Please start again."),
};

/** Why it is over, in the words of the server. */
export function ended({ reason, idle_seconds: idle }: Pick<DemoState, "reason" | "idle_seconds">): Words {
  if (reason === "idle" && idle) return { ...REASONS.idle!, text: nobody(long(idle)) };
  // The next phone would end within seconds, for the same reason.
  if (reason === "no_credit") return { ...REASONS.no_credit!, again: false };
  return REASONS[reason ?? ""] ?? REFUSALS.failed!;
}

/** Why the phone ends soon, whatever he does. The relay may have a reason that this page does not know. */
export const ENDS_BECAUSE: Record<string, string> = {
  no_credit: "the credit behind this link is used up",
  time_over: "the time that was set for it is nearly up",
};

/** "in about 5 minutes" */
export function soon(seconds: number): string {
  if (seconds <= 60) return "in less than a minute";
  const minutes = Math.round(seconds / 60);
  return minutes === 1 ? "in about 1 minute" : `in about ${minutes} minutes`;
}

/**
 * Beside "End the demo": what closing the page does instead. It ends nothing, unless our service
 * has said how long the page may be away.
 */
export function untilWhen(state: DemoState | undefined, page: "page" | "window"): string {
  const end = "That deletes the phone, with everything in it.";
  if (!state) return end;
  if (state.away_seconds) return `${end} If you close this ${page}, the demo ends soon after.`;
  return `${end} If you only close this ${page}, the phone goes on: open the same link in this browser to come back.`;
}

/** For each answer that is a no (docs/how-to/show-an-app-in-the-browser.md). */
export const REFUSALS: Record<string, Words> = {
  link_incomplete: say("This link is incomplete.", "Please open the whole link you were given. It has a long part after the # sign.", false),
  link_unknown: say("This link does not work.", "We found no app for it. A character may be missing. Please ask for the link again.", false),
  link_expired: say("This link has expired.", "The app's maker has ended it, or its last day is over. Ask for a new one.", false),
  app_does_not_start: say(
    "This app does not start.",
    "It failed to start three times in a row, so we closed the link. Please tell the person who gave it to you.",
    false,
  ),
  link_used_up: say("This link has been used up.", "It has been used the maximum number of times. Ask for a new one.", false),
  app_gone: say("This app is no longer available.", "Its maker has to build it again and give you a new link.", false),
  already_running: say("Someone is using this link right now.", "Only one person at a time can use a link. If that was you, go on in the browser where you opened it, or end the demo there."),
  too_many_for_workspace: say("This maker has too many demos.", "Too many are running right now. Please try again when one of them has ended."),
  busy: say("Too many people are here right now.", "Please try again in a few minutes."),
  switched_off: say("Demos are switched off at the moment.", "Please try again later."),
  late_body: say("Your connection is too slow.", "Your request did not reach us in time, so nothing was started. Please try again."),
  offline: say("There is no connection.", "We could not reach our service. Check your network, then try again."),
  failed: say("That did not work.", "Something went wrong on our side. Please try again in a minute."),
};

/** The demo that this tab had is not known any more. */
export const UNKNOWN = say("This demo no longer exists.", "It has ended, and its machine is deleted.");

/** He pressed "End". It is over when the service says so, and until then the phone runs and its maker pays. */
export const ENDING = "We are ending the demo.";
const TRYING = "We are trying again. Leave this open until you read that the demo is over.";
export const STILL_ENDING = `The demo has not ended yet: we do not reach its Mac. ${TRYING}`;
/** His own connection is away. */
export const NOT_ENDED = `The demo has not ended yet: we do not reach our service. ${TRYING}`;

/** Until the service has said the name. */
export const THE_APP = "The app";

/** What the phone is called. */
const PHONES: Record<Platform, string> = { ios: "iPhone", android: "Android phone" };
const phoneOf = (m?: { platform?: string }): string => PHONES[platformOf(m ?? {})!] ?? "phone";

/** An app for Android that needs one of these looks broken here, and is not. */
export const NOT_IN_THE_ANDROID_PHONE =
  "This Android phone has no Google services: signing in with Google, Google Maps and purchases do not work here. A video inside the app can stay black. That is because of this phone, not of the app.";

/** The relay says it after two minutes without the machine. How long it takes nobody knows, so there is no time in it. */
const AWAY =
  "The Mac that has this phone has lost its connection. The phone goes on by itself, with everything in it, and comes back here when the connection does. You can wait, or end it.";

/** The states of the device while there is no picture. */
const DEVICE: Record<string, string> = {
  installing: "The app is being installed.",
  launching: "The app is opening.",
  running: "The first picture is on its way.",
  app_stopped: "The first picture is on its way.",
  reconnecting: "The connection to the phone was lost for a moment. We are restoring it.",
  away: AWAY,
};

/** Said over the picture while it is not the app's: after a restart the old one stays until the app is there again. */
export const NOT_THERE: Record<string, string> = {
  launching: DEVICE.launching!,
  app_stopped: "The app has stopped. Press “Start the app again”.",
  // Said by the relay. What he does now gets nowhere, so the page takes nothing: see isCut.
  reconnecting: "We are restoring the connection to the phone. It keeps running, with everything in it. Please wait before you touch it or type.",
  away: AWAY,
};

/** Beside the field for text, which takes nothing while the phone cannot be reached. */
export const LOCKED = "You can type again when the phone is back.";

/** What happens now, before the first picture. */
export function waitingFor(s: DemoState, device?: string): string {
  if (s.state !== "waiting") {
    if (device === "booting") return `The simulated ${phoneOf(s)} is starting up.`;
    return (device && DEVICE[device]) || "A Mac is preparing a fresh machine for you.";
  }
  const { builds_before: n } = s;
  const builds = n === 1 ? "1 build is ahead of you" : n ? `${n} builds are ahead of you` : "";
  if (s.machine) {
    if (builds) return `${builds}.`;
    return n === 0 ? "It is your turn. We are waiting for a free Mac." : "We are waiting for a free Mac.";
  }
  const place = s.place && s.place > 1 ? `You are number ${s.place} in line.` : "You are next in line.";
  return builds ? `${place} ${builds} too.` : place;
}

/** For each who waits: it does not go on for ever. */
export const A_WAIT_ENDS = "If no Mac becomes free for a long time, the demo ends, and this start does not count.";

/** "2 minutes", "40 seconds" */
const long = (seconds: number) => (seconds < 90 ? `${seconds} seconds` : `${Math.round(seconds / 60)} minutes`);

/** What a visitor at a computer has to do while he waits. */
export const LEAVE_IT_OPEN = "Leave this open. You can do something else meanwhile: the title changes when the app is ready.";

/** And one with a phone. `held`: this page keeps the screen on. */
export const stayHere = (held: boolean): string =>
  held ? "Stay on this page: it keeps your screen on." : "Stay on this page, and touch it now and then to keep your screen on.";

/** While there is no connection. */
export function isKept({ state, away_seconds: away }: DemoState): string {
  return away ? ` We will keep ${state === "waiting" ? "your place" : "your app"} for ${long(away)}.` : "";
}

/** 0:07, 59:53, 1:02:05 */
export function clock(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  const two = (n: number) => String(n).padStart(2, "0");
  const [hours, minutes] = [Math.floor(s / 3600), Math.floor(s / 60) % 60];
  return `${hours ? `${hours}:${two(minutes)}` : minutes}:${two(s % 60)}`;
}

/** The steps under the bar. Each reads well before, while and after it happens. */
export const STEP_NAMES: Record<Step, string> = {
  line: "In line",
  machine: "Fresh machine",
  phone: "Phone starts",
  install: "App installs",
  open: "App opens",
};

/** What a start still takes, as exact as a guess can be. */
export function timeLeft(seconds: number): string {
  if (seconds <= 5) return "Almost there";
  if (seconds <= 50) return `About ${Math.ceil(seconds / 10) * 10} seconds left`;
  if (seconds <= 75) return "About 1 minute left";
  return seconds < 105 ? "About 90 seconds left" : `About ${Math.round(seconds / 60)} minutes left`;
}

/** Instead of a time that would be made up. */
export const TAKES_LONGER = "This takes longer than usual";
/** The server ends a start that brings no picture (`start_failed`). */
export const TELLS_YOU = "If the app does not start, this page tells you.";
