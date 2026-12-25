/** For which phone an app is, as the services say it (docs/contracts/builds-v1, docs/contracts/demo-v1). */
export type Platform = "ios" | "android";

/** Without the word it is the iPhone, for good. A word that this page does not know is undefined, and never the iPhone. */
export const platformOf = ({ platform }: { platform?: unknown }): Platform | undefined =>
  platform === undefined || platform === null || platform === "" ? "ios" : platform === "ios" || platform === "android" ? platform : undefined;
