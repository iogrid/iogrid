import type { Platform } from "@/lib/platform";

/**
 * What the page behind an install link says. The sentences about a link that does not work are
 * agreed with the app that installs on an iPhone: it says the same ones. So they are not to be
 * changed here alone. For Android there is no such app, and the ones for it are ours (android-words.ts).
 */
export interface Words {
  title: string;
  text: string;
}

/** The two addresses: /install/b for an app of one's own, /install/i for one of somebody else. */
export type At = "b" | "i";

/**
 * The heading is also what a messenger shows as the preview. So it names neither the app nor its
 * maker. Nor does it say for which phone it is: only the server knows that.
 */
export const HEADS: Record<At, Words> = {
  b: {
    title: "Your app is ready for your phone",
    text: "This link brings your own app to your phone.",
  },
  i: {
    title: "Somebody shares an app with you",
    text: "This link brings an app of somebody else to your phone.",
  },
};

/** An own link in the hands of somebody else would work too (ADR 0005, section 5). And a maker can call an app "Checked by iogrid". */
export const CAUTION: Record<At, string> = {
  b: "Have you not built an app? Then this link is not for you. Do not install it, whatever its name says.",
  i: "Install it only if you know who sent it to you. We have checked neither who that is nor the app, whatever its name says.",
};

export const NOT_WHOLE: Words = {
  title: "This link is not whole.",
  text: "A part of it got lost on the way. Go back to where you found it and open it there again, or ask for it once more in another way, such as by mail.",
};

const NEW_ONE: Record<Platform, Record<At, string>> = {
  ios: {
    b: "You get a new one on the page of your app: tap “Install on this iPhone” there once more.",
    i: "Ask whoever sent it to you for a new one.",
  },
  android: {
    b: "Make a new one in the same way as this one.",
    i: "Ask whoever sent it to you for a new one.",
  },
};

/** The browser may have the file all the same: it was used for that. */
const HAVE_IT: Record<Platform, string> = {
  ios: "",
  android: " Do you have the file of the app already? Then you need no link any more: open it, it is in your downloads.",
};

const over = (at: At, platform: Platform): Words => ({
  title: "This link no longer works.",
  text: `It was used already, or its time is over. ${NEW_ONE[platform][at]}${HAVE_IT[platform]}`,
});

/** The words of the server after which nothing makes this link work again. All others may pass. */
export const ENDS = new Map<string, (at: At, platform: Platform) => Words>([
  ["link_unknown", () => NOT_WHOLE],
  ["link_used", over],
  ["link_expired", over],
  ["link_replaced", (at, platform) => ({ title: "There is a newer version.", text: `This link belongs to an older one. ${NEW_ONE[platform][at]}` })],
  ["link_withdrawn", () => ({ title: "This link no longer works.", text: "It was taken back." })],
]);

/** Where the look at the link stands. */
export const NEWS = {
  before: "",
  asking: "One moment …",
  slow: "This takes longer than usual.",
  busy: "We cannot look at your link at the moment. This page tries again by itself.",
  offline: "We do not reach our service. Look at your connection: this page tries again by itself.",
  good: "The link is good. To look at it here does not use it up.",
};
export type News = keyof typeof NEWS;

/** `maker` is what somebody has claimed, until names are checked. */
export const claims = (maker: string) => `It says that it is from “${maker}”. We have not checked that.`;

/** For a kind of phone that came after this page. */
export const OTHER_PHONE: Words = {
  title: "This page does not know this kind of app yet.",
  text: "Load it again later. Nothing has happened to your link.",
};

/** "until Saturday 26 December at 04:07", and before we know it, or without the script, what holds for each link. */
const good = (until?: string) => `it is good ${until ? `until ${until}` : "for 24 hours after it was made"}.`;
const ONE_IPHONE = "It works once, for one iPhone.";
/** Before we know for which phone it is. */
export const KEEP_THE_LINK = `Keep this link: ${good()}`;
export const notOutYet = (until?: string) => `The app that installs it is not out yet. Keep this link: ${good(until)} ${ONE_IPHONE}`;
export const tapAgain = (until?: string) => `Then go back to where you found this link and tap it once more: ${good(until)} ${ONE_IPHONE}`;
/** On a computer, with an app that installs. */
export const openThere = (until?: string) => `Open it there: ${good(until)} ${ONE_IPHONE}`;
export const fiveTimes = (until?: string) => `Keep this link until you have the app: ${good(until)} It gives the app five times.`;
/** Why to copy the link: on the right phone, and on another device without a mouse, where a QR code is of no use. */
export const KEEP_IT = "Copy the link, so that you find it again.";
export const PASTE_IT = "Do you have the app already? Copy the link, open the app that installs it, and paste the link there.";
export const OTHER_BROWSER = "Does your browser not get the app? Copy the link, and open it in another browser, such as Chrome.";
export const SEND_IT: Record<Platform, string> = {
  ios: "This is not an iPhone. Open this link on your iPhone: copy it here, and send it there.",
  android: "This is not an Android phone. Open this link on your Android phone: copy it here, and send it there.",
};
/** No date is longer. */
export const LONGEST_DATE = "Wednesday 30 September at 00:00";
