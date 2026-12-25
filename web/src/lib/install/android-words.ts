/**
 * What the page behind an install link says about an app for Android (docs/contracts/builds-v1,
 * section 7). What Android itself says stands in “…”, in the words of its open sources, versions
 * 14 to 17. Samsung and others have an installer of their own, so the page does not promise them.
 */
import type { Words } from "./words";

/** Where the call for the file stands: it is asked for, on its way, or did not come. */
export const FILE_NEWS = {
  before: "",
  asking: "One moment …",
  given: "Your browser gets the file now. Go on with step 2.",
  offline: "We do not reach our service. Look at your connection, and tap once more.",
  failed: "We cannot give you the file at the moment. Tap once more in a minute.",
};

/** What a person taps, one thing after the other. Steps 3 and the scan come once for each browser and each app. */
export const STEPS: Words[] = [
  {
    title: "Tap “Get the app”.",
    text: "Your browser may say that the file might be harmful: it can say so of any app that is not from a store. Tap “Download anyway” only if you trust whoever made the app.",
  },
  {
    title: "Open the file.",
    text: "Tap “Open” as soon as your browser has it. If you have missed that, look for it in your downloads.",
  },
  {
    title: "Only the first time: allow your browser to install.",
    text: "Android says that your phone is not allowed to install unknown apps from this source. Tap “Settings”, switch on “Allow from this source”, and go back.",
  },
  {
    title: "Tap “Install”, or “Update” if you have the app already.",
    text: "If Google Play Protect has never seen the app, it asks to look at it first: tap “Scan app” and wait.",
  },
  {
    title: "Tap “Open”.",
    text: "From now on the app is among your others. Now take back what you have allowed in step 3: look for “Install unknown apps” in the settings of your phone.",
  },
];

/** What is in the way, by what somebody sees. `needs` is such as "Android 8.0 or later". */
export const troubles = (needs: string): Words[] => [
  {
    title: "Nothing happens when you tap",
    text: "Some messengers open a link in a small browser of their own, which gets no files. Copy the link below, and open it in the browser that you use otherwise.",
  },
  {
    title: "A Samsung phone does not let the app in",
    text: "Its “Auto Blocker” can do that. You find it in the settings under “Security and privacy”. Switch it off for the installation, and on again afterwards.",
  },
  {
    title: "“App not installed as package conflicts with an existing package.”",
    text: "The app is on your phone already, with another signature, for example from Google Play. There can be only one of them. If you remove that one first, what it has saved is lost.",
  },
  {
    title: "“App not installed.”",
    text: `Your Android may be too old: the app needs ${needs}. In the settings, “About phone” says which one you have.`,
  },
  {
    title: "Google Play Protect stops the app",
    text: "Only whoever made the app can change that: with a version for a newer Android, or without a right that Play Protect does not accept in an app from a web page, such as to read your text messages.",
  },
  {
    title: "“Your admin doesn’t allow installation of apps obtained from unknown sources”",
    text: "The phone is looked after by somebody: a company, a school, or a parent. Ask them.",
  },
];

/** What somebody has to know before, for each word of `warnings`. A word that is not here is left out. */
export const WARNINGS = new Map<string, string>([
  ["debug_key", "It is a test version, signed with a key for tests. Anybody can have such a key, so the signature does not say who made the app."],
  ["debuggable", "It is open for testing: a computer that you have allowed to test on this phone can read what you type into the app. Type nothing secret."],
  ["old_target", "It was made for an older Android. Google Play Protect may stop it on a new phone, and then only whoever made the app can help."],
  ["key_changed", "The version before this one had another signature. If that one is on your phone, remove it first. What it has saved is lost then."],
]);

/** The same for `registered`, as far as it is a reason to be careful. */
export const NOT_REGISTERED = new Map<string, string>([
  ["no", "Google does not know who signed this app. In the course of 2027 Android begins to refuse such apps."],
  ["other_key", "Google knows an app of this name with another signature. Install this one only if whoever made it can tell you why."],
]);

/** What stands under “More about this app”. */
export const registration = (registered?: string) =>
  registered === "yes" ? "yes" : registered === "no" ? "no" : registered === "other_key" ? "yes, but with another signature" : "we have not asked";

/** Refusals of the server for the file or, in most cases, for whoever makes the link (section `refusals` of the contract). */
export const REFUSALS = new Map<string, string>([
  ["not_signed", "This app has no signature yet, and Android takes none without. Whoever made it has to sign it."],
  ["other_platform", "This link is for an app of another kind of phone. Load this page again."],
  ["package_not_signed", "This app has no signature, and Android takes none without. Whoever made it has to sign it."],
  ["package_signature_too_old", "This app is signed in an old way that Android does not accept any more. Whoever made it has to sign it anew."],
  ["package_debug_key", "This app is signed with a key for tests, so it is not for others. Whoever made it has to sign it with a key of their own."],
  ["package_debuggable", "This app is open for testing, so it is not for others. Whoever made it has to build it for release."],
  ["package_target_too_old", "This app was made for an Android so old that new phones refuse it. Whoever made it has to build it for a newer one."],
  ["package_split", "This file is only a part of an app. Whoever made it has to build one that has everything in it."],
  ["package_is_bundle", "This file is for a store and cannot be installed. Whoever made it has to build an APK."],
  ["package_resources_compressed", "This app is packed in a way that Android does not accept any more. Whoever made it has to pack it anew."],
  ["package_not_the_build", "This file is not the app that was built. Whoever made it has to sign the built one."],
  ["package_key_changed", "This app has another signature than the version before it, so it does not install over that one. Whoever made it has to sign it with the same key."],
]);

/** What Android asks the person for, in plain words, by the names in the app. */
const ASKED: [RegExp, string][] = [
  [/^CAMERA$/, "your camera"],
  [/^RECORD_AUDIO$/, "your microphone"],
  [/^ACCESS_(FINE|COARSE|BACKGROUND)_LOCATION$/, "your location"],
  [/^((READ|WRITE)_CONTACTS|GET_ACCOUNTS)$/, "your contacts"],
  [/^(READ|WRITE)_CALENDAR$/, "your calendar"],
  [/^((READ|SEND|RECEIVE)_SMS|RECEIVE_(MMS|WAP_PUSH))$/, "your text messages"],
  [/^((READ|WRITE)_CALL_LOG|PROCESS_OUTGOING_CALLS|CALL_PHONE|ANSWER_PHONE_CALLS|READ_PHONE_(STATE|NUMBERS))$/, "your phone calls"],
  [/^(READ_MEDIA_(IMAGES|VIDEO|VISUAL_USER_SELECTED)|ACCESS_MEDIA_LOCATION)$/, "your photos and videos"],
  [/^READ_MEDIA_AUDIO$/, "your music"],
  [/^(READ|WRITE|MANAGE)_EXTERNAL_STORAGE$/, "your files"],
  [/^(BODY_SENSORS(_BACKGROUND)?|health\..+)$/, "your health data"],
  [/^ACTIVITY_RECOGNITION$/, "how you move"],
  [/^(BLUETOOTH_(SCAN|CONNECT|ADVERTISE)|NEARBY_WIFI_DEVICES|UWB_RANGING)$/, "devices near you"],
  [/^POST_NOTIFICATIONS$/, "notifications"],
  [/^SYSTEM_ALERT_WINDOW$/, "to show itself over other apps"],
  [/^REQUEST_INSTALL_PACKAGES$/, "to install other apps"],
];

/** Each thing once. What Android gives without a question is not in it: the page has the whole list elsewhere. */
export function asksFor(permissions: string[]): string[] {
  const names = permissions.filter((p) => p.startsWith("android.permission.")).map((p) => p.slice("android.permission.".length));
  return ASKED.filter(([name]) => names.some((n) => name.test(n))).map(([, words]) => words);
}
