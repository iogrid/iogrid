import type { DemoState } from "./protocol";

/** What the page says. One place, so that each word of the server has a sentence. */
export interface Words {
  title: string;
  text: string;
  /** Starting again can help. */
  again: boolean;
}

const say = (title: string, text: string, again = true): Words => ({ title, text, again });

/** For each reason with which a demo ends (ADR 0006). */
export const REASONS: Record<string, Words> = {
  ended_by_visitor: say("You have ended the demo.", "The machine is deleted, with everything that you typed."),
  left: say("The demo has ended.", "This page was away for too long. Please start again, and stay on it until the app is ready."),
  idle: say("The demo has ended.", "Nobody touched the app for a while. We need the machine for the next person."),
  time_over: say("The time is over.", "Each demo has the same length. The machine is deleted, with everything that you typed."),
  device_lost: say("The machine is gone.", "The Mac that showed the app does not answer any more. That was not your fault. Please start again."),
  start_failed: say("The app did not start.", "No picture came in time. You can start again. If it happens again, tell the person who gave you the link."),
  no_machine: say("No Mac was free.", "All Macs were busy for a long time. The start does not count. Please try again later."),
  link_ended: say("The link is closed.", "The maker of the app has ended this link. Ask for a new one.", false),
  switched_off: say("Demos are switched off at the moment.", "That is for all demos, not only for yours. Please try again later."),
  interrupted: say("The demo was interrupted.", "Something on our side stopped. Please start again."),
};

/** For each answer that is a no (docs/how-to/show-an-app-in-the-browser.md). */
export const REFUSALS: Record<string, Words> = {
  link_incomplete: say("This link is not complete.", "Open the whole link that you were given. It has a long part after the # sign.", false),
  link_unknown: say("This link does not work.", "There is no app behind it. Perhaps a letter is missing. Ask for the link again.", false),
  link_expired: say("This link is over.", "Links work for a few days only, and their maker can close them. Ask for a new one.", false),
  app_does_not_start: say(
    "This app does not start.",
    "Three starts in a row brought no picture, so the link has ended. Tell the person who gave it to you.",
    false,
  ),
  link_used_up: say("This link is used up.", "It has been started as often as it may be. Ask for a new one.", false),
  app_gone: say("The app is not there any more.", "Its maker has to build it again and give you a new link.", false),
  already_running: say("Somebody is using this link now.", "One person at a time can use a link. If that was you on another page, go on there, or wait five minutes."),
  too_many_for_workspace: say("Too many demos of this maker.", "Too many are running now, or were started today. Please try again later."),
  busy: say("Too many people are here now.", "Please try again in a few minutes."),
  switched_off: say("Demos are switched off at the moment.", "Please try again later."),
  late_body: say("The connection is too slow.", "Your call did not reach us in time, so nothing was started. Please try again."),
  offline: say("There is no connection.", "We could not reach our service. Look at your network, then try again."),
  failed: say("That did not work.", "The fault is on our side. Please try again in a minute."),
};

/** The demo that this tab had is not known any more. */
export const UNKNOWN = say("This demo is not there any more.", "It has ended, and its machine is deleted.");

/** He pressed "End", and nobody has said yet that it is so: without him the machine is deleted as well. */
export const UNHEARD = say(
  "You have ended the demo.",
  "We have no answer yet, perhaps because the connection is lost. The machine is deleted within two minutes, with everything that you typed.",
);

/** The states of the device while there is no picture. No step has a time that it surely keeps. */
const STEPS: Record<string, string> = {
  booting: "The simulated iPhone starts. That can take a few minutes.",
  installing: "The app is being installed.",
  launching: "The app opens.",
  running: "The first picture is on its way.",
};

/** What happens now, before the first picture. */
export function waitingFor(s: DemoState, device?: string): string {
  if (s.state !== "waiting") return (device && STEPS[device]) || "A Mac prepares a fresh machine for you.";
  const { builds_before: n } = s;
  const builds = n === 1 ? "1 build is before you" : n ? `${n} builds are before you` : "";
  if (s.machine) {
    if (builds) return `${builds}.`;
    return n === 0 ? "It is your turn. We wait for a free Mac." : "We wait for a free Mac.";
  }
  const place = s.place && s.place > 1 ? `You are number ${s.place} in the line.` : "You are the next one in the line.";
  return builds ? `${place} ${builds} too.` : place;
}

/** For a visitor who has builds before him. */
export const WHAT_A_BUILD_IS =
  "A build is an app that a Mac puts together for its maker. Nobody knows before how long one takes, and new ones can still go before you.";

/** For each who waits: it does not go on for ever. */
export const A_WAIT_ENDS = "If no Mac gets free for a long time, the demo ends. Then this start does not count.";

/** "2 minutes", "40 seconds" */
const long = (seconds: number) => (seconds < 90 ? `${seconds} seconds` : `${Math.round(seconds / 60)} minutes`);

/** What the visitor has to do while he waits. `held`: this page keeps the screen on. */
export function stayHere({ away_seconds: away }: DemoState, phone: boolean, held: boolean): string {
  if (!phone) return "Leave this page open. You can look at another tab: the title of this one changes when the app is ready.";
  const back = away ? `come back within ${long(away)}, or the demo ends` : "come back soon";
  return held
    ? `Stay on this page: it keeps your screen on. If you have to leave it, ${back}.`
    : `Touch this page now and then: your phone does not let it keep the screen on, perhaps to save power. If the screen goes off, ${back}.`;
}

/** While there is no connection. */
export function isKept({ state, away_seconds: away }: DemoState): string {
  return away ? ` ${state === "waiting" ? "Your place" : "Your app"} is kept for ${long(away)}.` : "";
}

/** 0:07, 12:30 */
export function clock(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/** "about 4 minutes", for a length that was measured. */
export function about(seconds: number): string {
  if (seconds < 90) return `about ${Math.max(10, Math.round(seconds / 10) * 10)} seconds`;
  return `about ${Math.round(seconds / 60)} minutes`;
}

/** How long it takes, only if that was measured. */
export function typical(s: DemoState): string {
  const { typical_start_seconds: seconds, typical_of_starts: starts } = s;
  if (!seconds || !starts) return "We have not measured yet how long it takes, so we do not name a time.";
  return starts === 1
    ? `The last start took ${about(seconds)}, once its machine was there.`
    : `Half of the last ${starts} starts took ${about(seconds)} or less, once the machine was there.`;
}
