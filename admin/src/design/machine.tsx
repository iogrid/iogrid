import * as React from "react";

import { boxNamed, Device } from "./device";
import type { Os } from "./os";

const OS: Record<string, Os> = { PLATFORM_WINDOWS: "win", PLATFORM_LINUX: "linux", PLATFORM_MACOS: "mac" };

/** A machine as it stands on a table (device.tsx, the same file as in the website). Of one that has not said what it is, its place stays empty. */
export function Machine({ platform, name, model }: { platform?: string; name?: string; model?: string }) {
  const os = OS[platform ?? ""];
  return os ? <Device os={os} box={boxNamed(os, name ?? "", model)} /> : <span className="os" aria-hidden="true" />;
}
