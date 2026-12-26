"use client";

import dynamic from "next/dynamic";
import { usePathname } from "next/navigation";

/**
 * What every page has around it but /demo and those below /install/. In a file of its own: the
 * browser runs all client parts that the layout names, also those that a page does not use, and
 * there neither a wallet nor the styles of the toasts have a place. The server still renders it.
 */
const All = dynamic(() => import("./site-providers-all"));

/** The outside and the door: no wallet and no toast there, and a stranger loads neither. */
const OUTSIDE = /^\/(?:$|(?:prices|today|help|in|ask|soon)(?:\/|$))/;

export function SiteProviders({ children }: { children: React.ReactNode }) {
  return OUTSIDE.test(usePathname() ?? "") ? children : <All>{children}</All>;
}
