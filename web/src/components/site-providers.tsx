"use client";

import dynamic from "next/dynamic";

/**
 * What every page has around it but /demo and those below /install/. In a file of its own: the
 * browser runs all client parts that the layout names, also those that a page does not use, and
 * there neither a wallet nor the styles of the toasts have a place. The server still renders it.
 */
export const SiteProviders = dynamic(() => import("./site-providers-all"));
