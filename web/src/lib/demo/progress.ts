import { platformOf, type Platform } from "@/lib/platform";

import { isCut, type DemoState } from "./protocol";

/**
 * How far the start of a demo is, before its first picture. The page is told which step is on.
 * How far the step itself is nobody tells it: that is a guess from how long the step usually
 * takes, and it slows down before the end of the step instead of running into the next one.
 */

/** In this order, and none twice. */
export const STEPS = ["line", "machine", "phone", "install", "open"] as const;
export type Step = (typeof STEPS)[number];

/**
 * The usual seconds of each step, as a visitor's page saw them in the starts of 25 December 2026:
 * iPhone 34 to 36, 57 to 64, 1, and 2 to 4; Android 11 to 14, 13 to 15, 1 to 2, and 1 to 4.
 * Nobody knows how long the line takes, so it has no figure and the bar stands still in it.
 */
export const USUAL: Record<Platform, Record<Step, number>> = {
  ios: { line: 0, machine: 35, phone: 60, install: 1, open: 3 },
  android: { line: 0, machine: 12, phone: 14, install: 2, open: 2 },
};

/** All steps together: the rest comes with the picture, and then the bar is gone. */
const FULL = 0.98;

/** So much of a step passes as fast as usual; after that the bar slows down. */
const STEADY = 0.8;

export interface Progress {
  step: Step;
  /** When the page heard of the step. */
  at: number;
  /** When this was worked out. */
  now: number;
  /** How much of the bar is full, from 0 to 1. It never becomes less. */
  share: number;
  platform: Platform;
}

function stepOf(state: DemoState, device?: string): Step {
  if (state.state === "waiting") return "line";
  switch (device) {
    case undefined:
    case "reconnecting":
    case "away":
      return "machine";
    case "booting":
      return "phone";
    case "installing":
      return "install";
    default:
      return "open";
  }
}

/** How much of a step is over after `x` times its usual length: 0.9 after once, and never all of it. */
function part(x: number): number {
  const late = x - STEADY;
  const rest = 1 - STEADY;
  return late <= 0 ? x : STEADY + (rest * late) / (late + rest);
}

const sum = (platform: Platform, from: number, to: number = STEPS.length) =>
  STEPS.slice(from, to).reduce((n, s) => n + USUAL[platform][s], 0);

const elapsed = ({ at, now }: Progress) => Math.max(0, now - at) / 1000;

function shareAt(p: Progress): number {
  const usual = USUAL[p.platform][p.step];
  const own = usual && usual * part(elapsed(p) / usual);
  return (FULL * (sum(p.platform, 0, STEPS.indexOf(p.step)) + own)) / sum(p.platform, 0);
}

/**
 * The next look at a start: after a message, after a second, after a reload. `was` is the last
 * one. Without a state (a reload, before the first message) the last one simply goes on.
 */
export function goOn(was: Progress | undefined, now: number, state?: DemoState, device?: string): Progress | undefined {
  if (!was && !state) return undefined;
  const platform = state ? (platformOf(state) ?? "ios") : was!.platform;
  // The line of the machine is away for a moment: that is no news of the start.
  const told = state && !(was && isCut(device)) ? stepOf(state, device) : was!.step;
  // A message that comes late or twice changes nothing. Only the line can come again: then another Mac begins anew.
  const same = was && told !== "line" && STEPS.indexOf(told) <= STEPS.indexOf(was.step);
  const step = same ? was.step : told;
  const at = was?.step === step ? was.at : now;
  const next: Progress = { step, at, now, share: was?.share ?? 0, platform };
  return { ...next, share: Math.max(next.share, shareAt(next)) };
}

/** The step takes clearly longer than it usually does. */
export function isLate(p: Progress): boolean {
  const usual = USUAL[p.platform][p.step];
  return usual > 0 && elapsed(p) > usual + Math.max(5, usual / 4);
}

/** From the first step to the picture, when nobody is before him. */
export const usualSeconds = (platform: Platform): number => sum(platform, 0);

/** The usual seconds to the picture. Undefined where they would be made up: in the line, and when it takes longer. */
export function secondsLeft(p: Progress): number | undefined {
  if (p.step === "line" || isLate(p)) return undefined;
  return Math.max(0, USUAL[p.platform][p.step] - elapsed(p)) + sum(p.platform, STEPS.indexOf(p.step) + 1);
}
