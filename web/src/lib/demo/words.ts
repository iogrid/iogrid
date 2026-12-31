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
  device_lost: say("The machine stopped responding.", "We lost contact with the machine that was running the app. That was not your fault. Please start again."),
  start_failed: say("The app did not start.", "It took too long for a picture to appear. You can start again. If it keeps happening, tell the person who gave you the link."),
  no_room: say("The app did not start.", "Its maker keeps so many files with us that there is no room to start it. Please tell the person who gave you the link."),
  no_machine: say("No machine was free.", "All our machines were busy for a long time. This start does not count. Please try again later."),
  link_ended: say("This link has been closed.", "The app's maker has closed it. Ask for a new one.", false),
  switched_off: say("Demos are switched off at the moment.", "This is not because of your link. Please try again later."),
  interrupted: say("The demo was interrupted.", "Something went wrong on our side. Please start again."),
  moving: say("This phone is gone.", "The computer that it ran on gets an update, or its owner needs it. What you did on the phone is deleted with it. Start again, and you get a new one on another computer."),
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
  moving: "the computer that it runs on gets an update, or its owner needs it. Then you can start a new one",
};

/** "in about 5 minutes" */
export function soon(seconds: number): string {
  if (seconds <= 60) return "in less than a minute";
  const minutes = Math.round(seconds / 60);
  return minutes === 1 ? "in about 1 minute" : `in about ${minutes} minutes`;
}

/** An end that comes within two minutes, to the second: "in 1:08 minutes", "in 45 seconds" */
export function soonExactly(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  if (s > 60) return `in ${clock(s)} minutes`;
  return `in ${s} ${s === 1 ? "second" : "seconds"}`;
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
  too_many_starts: say("This maker's apps were started too often today.", "They were started many times and hardly used. Please try again tomorrow."),
  busy: say("Too many people are here right now.", "Please try again in a few minutes."),
  switched_off: say("Demos are switched off at the moment.", "Please try again later."),
  late_body: say("Your connection is too slow.", "Your request did not reach us in time, so nothing was started. Please try again."),
  offline: say("There is no connection.", "We could not reach our service. Check your network, then try again."),
  failed: say("That did not work.", "Something went wrong on our side. Please try again in a minute."),
};

/** The demo that this tab had is not known any more. */
export const UNKNOWN = say("This demo no longer exists.", "It has ended, and its machine is deleted.");

/** Until the service has said the name. */
export const THE_APP = "The app";

/** What the phone is called. */
const PHONES: Record<Platform, string> = { ios: "iPhone", android: "Android phone" };
const phoneOf = (m?: { platform?: string }): string => PHONES[platformOf(m ?? {})!] ?? "phone";

/** An app for Android that needs one of these looks broken here, and is not. */
export const NOT_IN_THE_ANDROID_PHONE =
  "This Android phone has no Google services: signing in with Google, Google Maps and purchases do not work here. A video inside the app can stay black. That is because of this phone, not of the app.";

/** To the owner of an Android phone. It is saved with its lock, and the version before mostly has it too. */
export const FORGOTTEN_LOCK =
  "Have you set a screen lock and forgotten how to open it? Then nobody can open this phone any more, and neither can we. Only one thing helps: delete it on the page with all your phones, and make a new one.";

/** The states of the device while there is no picture. For `away` see voice.ts. */
const DEVICE: Record<string, string> = {
  installing: "The app is being installed.",
  launching: "The app is opening.",
  running: "The first picture is on its way.",
  app_stopped: "The first picture is on its way.",
  reconnecting: "The connection to the phone was lost for a moment. We are restoring it.",
};

/** Said over the picture while it is not the app's: after a restart the old one stays until the app is there again. */
export const NOT_THERE: Record<string, string> = {
  launching: DEVICE.launching!,
  app_stopped: "The app has stopped. Press “Start the app again”.",
  // Said by the relay. What he does now gets nowhere, so the page takes nothing: see isCut.
  reconnecting: "We are restoring the connection to the phone. It keeps running, with everything in it. Please wait before you touch it or type.",
};

/** Beside the field for text, which takes nothing while the phone cannot be reached. */
export const LOCKED = "You can type again when the phone is back.";

/** "A Mac with macOS 26 or newer can". Undefined: nobody knows which. */
export const whichCan = ({ could_run: kind }: { could_run?: string }): string | undefined => (kind ? `${kind[0]!.toUpperCase()}${kind.slice(1)} can` : undefined);

/** What happens now, before the first picture. */
export function waitingFor(s: DemoState, device?: string): string {
  if (s.state !== "waiting") {
    if (device === "booting") return `The simulated ${phoneOf(s)} is starting up.`;
    return (device && DEVICE[device]) || "A fresh machine is being prepared for you.";
  }
  if (s.none_can) {
    const which = whichCan(s);
    return `No connected computer can run this right now.${which ? ` ${which}.` : ""} It starts by itself when one is there.`;
  }
  // What the others wait with is nothing to him: a phone, or a build. Who stands in line before him and has
  // an order already is in both numbers, so their sum would count him twice.
  const others = Math.max(s.machine ? 0 : (s.place ?? 1) - 1, s.builds_before ?? 0);
  if (others > 0) return others === 1 ? "1 other is before you." : `${others} others are before you.`;
  if (!s.machine) return "You are next in line.";
  return s.builds_before === 0 ? "It is your turn. We are waiting for a free machine." : "We are waiting for a free machine.";
}

/** For each who waits: it does not go on for ever. */
export const A_WAIT_ENDS = "If no machine becomes free for a long time, the demo ends, and this start does not count.";

/** "2 minutes", "40 seconds" */
const long = (seconds: number) => (seconds < 90 ? `${seconds} seconds` : `${Math.round(seconds / 60)} minutes`);

/** What a visitor at a computer has to do while he waits. */
export const LEAVE_IT_OPEN = "Leave this open. You can do something else meanwhile: the title changes when it is ready.";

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
export const TELLS_YOU = "If it does not start, this page tells you.";
