import { call } from "@/lib/visitor-call";

/** What a link that can still be used is for (ADR 0005, section 2). */
export interface Found {
  /** "own": the app of whoever has built it. Else it is from somebody else. */
  kind: string;
  name: string;
  /** Empty as long as nobody checks who a maker is. */
  maker: string;
  /** In bytes. */
  size: number;
  usable: boolean;
  minimum_ios?: string;
  expires_at?: string;
}

/** Looks at a link and never uses it up. A crowd can keep the server from answering for up to 50 seconds. */
export const lookUp = (base: string, reference: string) =>
  call<Found>(
    `${base}/v1/install-links/lookup`,
    { body: { reference }, seconds: 70 },
    (v) => typeof v.kind === "string" && typeof v.name === "string" && typeof v.maker === "string" && typeof v.size === "number" && typeof v.usable === "boolean",
  );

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

/** "Saturday 26 December at 04:07", in the time of whoever looks; undefined if the server does not say it. */
export function day(time?: string): string | undefined {
  const at = new Date(time ?? "");
  if (Number.isNaN(at.getTime())) return undefined;
  return at.toLocaleString("en-GB", { weekday: "long", day: "numeric", month: "long", hour: "2-digit", minute: "2-digit" });
}
