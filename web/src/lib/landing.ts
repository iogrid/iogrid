import { siteUrl } from "@/lib/hosts";

/** The way into the console: src/app/start/page.tsx knows to which side of it. */
export const START = "/start";

/** Which side of the console somebody used last. The browser keeps it, and only /start reads it. */
export const SIDE_COOKIE = "iogrid-side";

/**
 * Where a sign-in leads: to the page that was wanted, else into the console. The public home
 * page is for whoever does not know ioGrid yet, not for somebody who has just signed in.
 */
export function landing(callbackUrl?: string): string {
  if (!callbackUrl || !URL.canParse(callbackUrl, siteUrl())) return START;
  const { origin, pathname } = new URL(callbackUrl, siteUrl());
  return origin === siteUrl() && pathname === "/" ? START : callbackUrl;
}
