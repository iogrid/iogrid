import * as React from "react";

import type { Step } from "./progress";
import type { DemoState } from "./protocol";
import { ENDS_BECAUSE, UNKNOWN, ended, untilWhen, type Words } from "./words";

/**
 * To whom the page of a phone speaks. A visitor has the link of somebody else, and his demo is
 * deleted when it ends. The owner of a phone pauses it, pays for it, and opens it again. All else
 * on the page is the same for both, and stands in words.ts.
 */
export interface Voice {
  /** What its owner calls the phone. Without it the phone has the name of its app. */
  name?: string;
  /** While more than one app is being installed. */
  installs?: string;
  /** Before the picture, where no app opens by itself: a phone of one's own shows its home screen, or its lock. */
  opens?: string;
  /** Steps under the bar that are called otherwise. */
  steps?: Partial<Record<Step, string>>;
  /** The title of the tab while he is in line, and what happens then where that is said otherwise. */
  waits: string;
  waitsFor?(state: DemoState, device?: string): string;
  /** The button that stops the phone, and the question behind it. Without `asks` it stops at once: nothing is lost by it. `open`: nothing is lost before it is open. */
  asks: boolean | "open";
  end: string;
  /** The same in one word, where there is little room. */
  brief: string;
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
  /** Over the picture that stands still: the page has lost its line, and the phone goes on. */
  cut: string;
  /** The end was wanted. It is over when the service says so, and until then the phone runs and somebody pays. */
  ending: {
    /** The title of the tab. */
    title: string;
    now: string;
    /** That takes long: the machine has no line, or this page has none. */
    noMac: string;
    noService: string;
  };
  /** The relay says it after two minutes without the machine. How long it takes nobody knows, so there is no time in it. */
  away: string;
  /** Escape, twice: the keys come back from the phone to the page. */
  leaves?(): void;
  ended(state: Pick<DemoState, "reason" | "idle_seconds">): Words;
  /** The service does not know it any more. */
  unknown: Words;
}

/** The same for both, but for what one can do about it. */
export const away = (or: string) =>
  `The Mac that has this phone has lost its connection. The phone goes on by itself, with everything in it, and comes back here when the connection does. You can wait, or ${or}.`;
/** What is not over yet, and until when to stay. */
export const notYet = (what: string, whom: string, until: string) =>
  `${what} yet: we do not reach ${whom}. We are trying again. Leave this open until you read that ${until}.`;

export const VISITOR: Voice = {
  waits: "Waiting for a free machine",
  asks: true,
  end: "End the demo",
  brief: "End",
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
  ending: {
    title: "Ending the demo",
    now: "We are ending the demo.",
    noMac: notYet("The demo has not ended", "its Mac", "the demo is over"),
    noService: notYet("The demo has not ended", "our service", "the demo is over"),
  },
  away: away("end it"),
  ended,
  unknown: UNKNOWN,
};

const Voices = React.createContext(VISITOR);
export const Speaks = Voices.Provider;
export const useVoice = () => React.useContext(Voices);
