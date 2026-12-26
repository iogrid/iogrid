/**
 * What a Mac does while it gets ready, in words for its owner. The program tells it to the service in its own
 * words, and some of those are lines of the tools that it runs: none of them is ever shown. What it can say
 * stands in daemon/crates/workload-ios/src (images.rs, make.rs, android.rs), and a test holds this list against it.
 */
export interface Step {
  text: string;
  /** How far it is with this step, in percent, where that is known. */
  percent?: number;
}

const STEPS: [RegExp, string][] = [
  [/^fetching the image for Xcode/, "It loads macOS and Xcode"],
  [/^making the image for Xcode/, "It sets up the iPhone"],
  [/^the image: (checking the signature of|copying|the first start of) Xcode/, "It sets up Xcode"],
  [/^the image: (the iOS platform from Apple|Downloading iOS )/, "It loads iOS from Apple"],
  [/^starting the iPhone in|^the image: (preparing the libraries of iOS|the first start of the simulator)/, "It starts an iPhone for the first time"],
  [/^looking into the image|^the image: looking whether/, "It looks whether all is there"],
  [/^making the image for Android/, "It sets up Android"],
  [/^fetching the base with Debian|^the image: (the packages of Debian|Java 17)/, "It loads what Android needs"],
  [/^the image: Android from its open sources/, "It loads Android"],
  [/^the image: the first start of the phone/, "It starts an Android phone for the first time"],
  [/^the (Android )?image: trying it in a copy/, "It tries it once"],
  [/^the image waits until no build and no phone runs/, "It goes on when nothing runs on it any more"],
];

/** For all else, and so for each line that nobody has thought of. */
export const SETS_UP = "It is setting itself up";

export function stepOf(words: string): Step {
  const text = STEPS.find(([line]) => line.test(words))?.[1] ?? SETS_UP;
  // Of the lines with a percent sign only these two tell how far the step is.
  const found = /^fetching .*\((\d{1,3})%\)$/.exec(words) ?? /^the image: Downloading iOS .*?: (\d{1,3})(?:\.\d+)?%/.exec(words);
  const percent = found ? Number(found[1]) : undefined;
  return percent !== undefined && percent <= 100 ? { text, percent } : { text };
}

/** Whether it gets Android ready beside the iPhone, which it has: then it takes work meanwhile. */
export const addsAndroid = (cannotFetch: string | undefined) => /^(making the image for Android|fetching the base with Debian)/.test(cannotFetch ?? "");
