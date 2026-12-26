import { siteUrl } from "@/lib/hosts";

/** Where everybody begins who is signed in: what he has here, on one page. */
export const START = "/home";

/**
 * Where a sign-in leads: to the page that was wanted, else to Home. The public first
 * page is for whoever does not know ioGrid yet, not for somebody who has just signed in.
 */
export function landing(callbackUrl?: string): string {
  if (!callbackUrl || !URL.canParse(callbackUrl, siteUrl())) return START;
  const { origin, pathname } = new URL(callbackUrl, siteUrl());
  return origin === siteUrl() && pathname === "/" ? START : callbackUrl;
}
