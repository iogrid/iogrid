import * as React from "react";

import type { DemoState } from "./protocol";
import { ENDS_BECAUSE, NOT_ENDED, UNKNOWN, ended, untilWhen, type Words } from "./words";

/**
 * To whom the page of a phone speaks. A visitor has the link of somebody else, and his demo is
 * deleted when it ends. The owner of a phone pauses it, pays for it, and opens it again. All else
 * on the page is the same for both, and stands in words.ts.
 */
export interface Voice {
  /** What its owner calls the phone. Without it the phone has the name of its app. */
  name?: string;
  /** The button that stops the phone, and the question behind it. */
  end: string;
  question: { title: string; text: string; yes: string };
  /** Under that button: what closing the page does instead. */
  untilWhen(state: DemoState | undefined, page: "page" | "window"): string;
  /** The name of the bar. */
  start: string;
  /** The title of the tab while the phone starts. */
  starts: string;
  /** Before the service has said anything. */
  looks: string;
  /** Behind "This phone ends in about 5 minutes: ". */
  because: Record<string, string>;
  /** Where whoever pays for it buys tokens. It opens beside the phone, so that this stays. */
  buy?: string;
  /** What it has used so far, in the menu. */
  used?: React.ReactNode;
  /** Over the picture that stands still: the page has lost its line, and the phone goes on. */
  cut: string;
  /** The end was wanted, and nobody has heard it. */
  unheard: string;
  ended(state: Pick<DemoState, "reason" | "idle_seconds">): Words;
  /** The service does not know it any more. */
  unknown: Words;
}

export const VISITOR: Voice = {
  end: "End the demo",
  question: {
    title: "End the demo?",
    text: "The machine will be deleted, with everything in it. Starting again will take time.",
    yes: "End it",
  },
  untilWhen,
  start: "Start of the demo",
  starts: "Your demo is starting",
  looks: "We are looking for your demo.",
  because: ENDS_BECAUSE,
  cut: "No connection. The demo goes on, and we are trying again.",
  unheard: NOT_ENDED,
  ended,
  unknown: UNKNOWN,
};

const Voices = React.createContext(VISITOR);
export const Speaks = Voices.Provider;
export const useVoice = () => React.useContext(Voices);
