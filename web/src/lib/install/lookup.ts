import { call } from "@/lib/visitor-call";

export type Platform = "ios" | "android";

/** What a link that can still be used is for (ADR 0005, section 2; docs/contracts/builds-v1, section 7). */
export interface Found {
  /** "own": the app of whoever has built it. Else it is from somebody else. */
  kind: string;
  /** Read it with `platformOf`. */
  platform?: string;
  name: string;
  /** Empty as long as nobody checks who a maker is. */
  maker: string;
  /** In bytes. */
  size: number;
  usable: boolean;
  minimum_ios?: string;
  expires_at?: string;
  /** From here on for Android only. The version as people know it, such as "8.0". */
  minimum_android?: string;
  package_name?: string;
  certificate_sha256?: string;
  /** Whether Google knows the maker: "yes", "no", "other_key" or "unknown". */
  registered?: string;
  /** By Android's names. */
  permissions?: string[];
  /** Words of WARNINGS (words.ts). */
  warnings?: string[];
}

/** Without the word it is the iPhone, for good. A word that this page does not know is undefined, and never the iPhone. */
export const platformOf = ({ platform }: Found): Platform | undefined =>
  !platform ? "ios" : platform === "ios" || platform === "android" ? platform : undefined;

const texts = (v: unknown) => v === undefined || (Array.isArray(v) && v.every((t) => typeof t === "string"));

/** Looks at a link and never uses it up. A crowd can keep the server from answering for up to 50 seconds. */
export const lookUp = (base: string, reference: string) =>
  call<Found>(
    `${base}/v1/install-links/lookup`,
    { body: { reference }, seconds: 70 },
    (v) =>
      typeof v.kind === "string" &&
      typeof v.name === "string" &&
      typeof v.maker === "string" &&
      typeof v.size === "number" &&
      typeof v.usable === "boolean" &&
      texts(v.permissions) &&
      texts(v.warnings),
  );

/** Where the browser fetches the file of an Android app, for ten minutes. */
export interface Download {
  url: string;
}

/** Asks for such an address. A link gives five of them. */
export const askForFile = (base: string, reference: string) =>
  call<Download>(`${base}/v1/install-links/download`, { body: { reference }, seconds: 70 }, (v) => typeof v.url === "string" && isFile(base, v.url));

/** The browser is sent to this address. So it has to be one of build-gateway, and no other. */
const isFile = (base: string, url: string) =>
  URL.canParse(url) && new URL(url).origin === new URL(base).origin && new URL(url).pathname.startsWith("/v1/install-files/");

/** Seconds until the next try, after so many in a row without an answer that helps: 5, 10, 20, 40, 60, 60 … */
const later = (tries: number) => Math.min(60, 5 * 2 ** tries);

/**
 * Milliseconds until the next try, never less than the server wants. A little more by chance:
 * else all who were sent away in the same moment would come back in the same moment.
 */
export const waitFor = (tries: number, pause?: number) => (pause ?? later(tries)) * (1000 + Math.random() * 250);

/** An iPhone, also when its Safari was told to ask for the pages of a computer: then it says that it is a Mac. */
export function isIPhone({ userAgent, maxTouchPoints }: Navigator, { width, height }: Screen): boolean {
  return /iPhone|iPod/.test(userAgent) || (/Macintosh/.test(userAgent) && maxTouchPoints > 1 && Math.min(width, height) < 500);
}

/** An iPhone or an iPad: no app for Android gets onto it. */
export const isApple = ({ userAgent, maxTouchPoints }: Navigator): boolean =>
  /iPhone|iPod|iPad/.test(userAgent) || (/Macintosh/.test(userAgent) && maxTouchPoints > 1);

export const isAndroid = ({ userAgent }: Navigator): boolean => /Android/.test(userAgent);

/** The page stands inside another app, such as a messenger, and not in a browser: Android says it with "wv". */
export const isInsideApp = ({ userAgent }: Navigator): boolean => /Android[^)]*; wv\)/.test(userAgent);

/** "Saturday 26 December at 04:07", in the time of whoever looks; undefined if the server does not say it. */
export function day(time?: string): string | undefined {
  const at = new Date(time ?? "");
  if (Number.isNaN(at.getTime())) return undefined;
  return at.toLocaleString("en-GB", { weekday: "long", day: "numeric", month: "long", hour: "2-digit", minute: "2-digit" });
}
