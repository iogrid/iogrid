/**
 * The VPN through a person's own computer at home (docs/adr/0020-the-vpn-through-ones-own-home.md). No DOM here
 * but the navigator of the browser.
 */

export const VPN_PAGE = "/use/vpn";
export const VPN_HOME = "/api/v1/vpn/home";

/** The answer of `GET /api/v1/vpn/home` (gateway-bff, vpn_home.go). Only `on` is there while the VPN is off. */
export interface VpnHome {
  on: boolean;
  not_offered_in?: string[];
  gb_a_day?: number;
  computers?: VpnComputer[];
  devices?: VpnDevice[];
  /** We have stopped the VPN of this person over the computers of others. */
  stopped?: { reason: string; stopped_at: string } | null;
}

export interface VpnComputer {
  id: string;
  name: string;
  system: "mac" | "windows" | "linux" | "";
  /** It has reported in a moment ago. */
  there: boolean;
  /** Its owner has said yes at it, and it lets a device out now. */
  yes: boolean;
  /** Its country is known, and does not forbid it. */
  offered: boolean;
}

export interface VpnDevice {
  id: string;
  computer: string;
  computer_name: string;
  name: string;
  made_at: string;
  used_at: string | null;
  /** Bytes, both ways. */
  today: number;
}

/** What goes on with the homes of a person that people at our VPN go out through (docs/adr/0033). */
export const VPN_SHARES = "/api/v1/vpn/shares";

/** The answer of `GET /api/v1/vpn/shares` (gateway-bff, vpn_shares.go). Only `on` is there while that is not open. */
export interface VpnShares {
  on: boolean;
  computers?: SharedComputer[];
  /** How long one of them was there within these days, and whether that is enough for a month of the VPN for nothing. */
  month?: { minutes: number; needs_minutes: number; days: number; enough: boolean };
}

export interface SharedComputer {
  id: string;
  /** Its country is known, and does not forbid it. */
  offered: boolean;
  /** "off" is also what nobody knows, of a computer that is silent. */
  state: "on" | "waits" | "off";
  waits?: string;
  /** How many people it takes at once, and how many are there. */
  takes: number;
  guests: number;
}

export type Kind = "iPhone" | "iPad" | "Mac";
/** What can be in front of somebody: a device of Apple, one with Android, or a computer with Linux or Windows. */
export type Here = Kind | "Android" | "Linux" | "Windows";
type Says = Pick<Navigator, "userAgent" | "platform" | "maxTouchPoints">;

/** Which device of Apple this browser runs on, or null. An iPad says that it is a Mac, but no Mac has a touch screen. */
export function thisDevice({ userAgent, platform, maxTouchPoints }: Says = navigator): Kind | null {
  if (/iPhone|iPod/.test(userAgent)) return "iPhone";
  if (/iPad/.test(userAgent)) return "iPad";
  if (/^Mac/.test(platform)) return maxTouchPoints > 1 ? "iPad" : "Mac";
  return null;
}

/** An Android tablet that asks for the pages of a computer says that it is Linux too: it has a touch screen and an ARM chip. */
const isLinux = ({ userAgent, platform, maxTouchPoints }: Says) =>
  /X11;.*\bLinux\b/.test(userAgent) && !(maxTouchPoints > 1 && /arm|aarch/i.test(platform));

/** What this browser runs on, where the VPN can have something for it, or null. */
export function whatIsHere(says: Says = navigator): Here | null {
  const apple = thisDevice(says);
  if (apple) return apple;
  // An old phone with Windows says that it is one with Android too.
  if (says.userAgent.includes("Windows")) return says.userAgent.includes("Windows NT") ? "Windows" : null;
  if (says.userAgent.includes("Android")) return "Android";
  return isLinux(says) ? "Linux" : null;
}

/** The same as far as a request says it, so that the page begins with the right button. An iPad is a Mac here. */
export const deviceOf = (userAgent: string) => whatIsHere({ userAgent, platform: userAgent.includes("Macintosh") ? "Mac" : "", maxTouchPoints: 0 });

/** The places on /vpn that say how it comes onto a Mac and onto an Android phone. */
export const MAC_STEPS = "mac";
export const ANDROID_STEPS = "android";
/** The same for Linux and for Windows. Who comes with another device gets them only when the address asks. */
export const LINUX_STEPS = "linux";
export const LINUX_PAGE = `/vpn?on=linux#${LINUX_STEPS}`;
export const WINDOWS_STEPS = "windows";
export const WINDOWS_PAGE = `/vpn?on=windows#${WINDOWS_STEPS}`;
/** The place there that says who sees what. The package for the Mac leads to it: it keeps this name. */
export const WHO_SEES_WHAT = "who-sees-what";

/** "the Mac, Windows and Linux": those that are there, in one sentence. */
export const all = (names: (string | false)[]) => new Intl.ListFormat("en-GB").format(names.filter((n): n is string => !!n));

/**
 * The countries of the list in program-gateway (coordinator/shared/ownhome), by the time that a device shows. It is
 * a word of the device and no proof, so the server goes by the country of the computer; this keeps the page from
 * asking somebody who is on a journey there. The time of Dubai is also that of Muscat, and both are in the list.
 */
const ZONES: Record<string, string> = {
  AE: "Asia/Dubai",
  BY: "Europe/Minsk",
  CN: "Asia/Shanghai Asia/Urumqi Asia/Chongqing Asia/Chungking Asia/Harbin Asia/Kashgar",
  IQ: "Asia/Baghdad",
  IR: "Asia/Tehran",
  KP: "Asia/Pyongyang",
  MM: "Asia/Yangon Asia/Rangoon",
  OM: "Asia/Muscat",
  RU:
    "Europe/Moscow Europe/Kaliningrad Europe/Samara Europe/Saratov Europe/Volgograd Europe/Astrakhan Europe/Ulyanovsk Europe/Kirov " +
    "Asia/Yekaterinburg Asia/Omsk Asia/Novosibirsk Asia/Barnaul Asia/Tomsk Asia/Novokuznetsk Asia/Krasnoyarsk Asia/Irkutsk Asia/Chita " +
    "Asia/Yakutsk Asia/Khandyga Asia/Vladivostok Asia/Ust-Nera Asia/Magadan Asia/Sakhalin Asia/Srednekolymsk Asia/Kamchatka Asia/Anadyr",
  TM: "Asia/Ashgabat Asia/Ashkhabad",
};

const zoneNow = () => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone;
  } catch {
    return "";
  }
};

/** Whether this device shows the time of a country in which we do not offer it. */
export const isWhereNotOffered = (countries: string[], zone = zoneNow()) =>
  countries.some((c) => ZONES[c]?.split(" ").includes(zone));

/** Why there is no file, by the word that the server put behind the "#". */
const NO_FILE: Record<string, string> = {
  vpn_off: "The VPN is not open yet.",
  not_offered: "We do not offer the VPN in the country of this computer.",
  not_yours: "This computer is not in your account.",
  not_found: "This computer is not in your account.",
  no_line: "This computer does not answer right now. Look whether it is awake, and whether you have said yes on it.",
  too_many: "You have ten devices already. End one of them first.",
  bad_request: "Give your device a name first.",
};
const FAILED = "That did not work. Try it once more.";

/** "#no_line" and its like. Undefined: there is nothing to say. */
export function whyNoFile(hash: string): string | undefined {
  const word = hash.replace(/^#/, "");
  if (!/^[a-z_]{1,40}$/.test(word)) return undefined;
  return NO_FILE[word] ?? FAILED;
}
export const isReason = (word: unknown): word is string => typeof word === "string" && /^[a-z_]{1,40}$/.test(word);

/** "1.2 GB", "340 MB". */
export function amountOf(bytes: number): string {
  const mb = bytes / 1e6;
  if (mb >= 1000) return `${(mb / 1000).toFixed(1)} GB`;
  return bytes > 0 && mb < 1 ? "less than 1 MB" : `${Math.round(mb)} MB`;
}
