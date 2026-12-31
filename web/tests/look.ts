import type { BrowserContext } from "@playwright/test";

/**
 * The website is dark until somebody chooses. A walk that looks at both looks is somebody who has chosen that it follows
 * the device, so that `emulateMedia` and the option `colorScheme` say which one he sees.
 */
export const followsTheDevice = (context: BrowserContext) =>
  context.addInitScript(() => {
    try {
      localStorage["iogrid-theme"] ??= "system";
    } catch {
      // A page that keeps nothing, such as an empty one.
    }
  });
