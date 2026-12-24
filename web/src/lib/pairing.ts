/** Adding a machine (#859): the one install command per system. No DOM here. */
export type SystemId = "mac" | "linux" | "win";

export const SYSTEMS: ReadonlyArray<{
  id: SystemId;
  label: string;
  /** Where the command is pasted. */
  shell: string;
  /** What the system asks for on the way. */
  rights: string;
  /** Stops the program until the next start of the system or log-in. */
  stop: string;
  /** Removes the program's service, identity and settings. */
  remove: string;
}> = [
  {
    id: "mac",
    label: "macOS",
    shell: "Terminal",
    rights: "The installer asks for your Mac password when it needs it.",
    stop: "iogridd stop",
    remove: "iogridd uninstall",
  },
  {
    id: "linux",
    label: "Linux",
    shell: "a terminal",
    rights: "The installer asks for your password when it needs it.",
    stop: "iogridd stop",
    remove: "iogridd uninstall",
  },
  {
    id: "win",
    label: "Windows",
    shell: "PowerShell",
    rights: "Windows asks once whether the installer may make changes.",
    // Both in a PowerShell that runs as administrator.
    stop: "sc.exe stop iogridd",
    remove: '& "$env:ProgramFiles\\iogrid\\iogridd.exe" uninstall',
  },
];

/**
 * The install command. With a token it installs, pairs and starts; without one
 * it updates a machine that is paired already.
 */
export function installCommand(system: SystemId, token?: string): string {
  switch (system) {
    case "mac":
      return `curl -fsSL https://iogrid.org/install/mac | ${token ? `IOGRID_PAIR_CODE=${token} ` : ""}sh`;
    case "linux":
      return `curl -fsSL https://iogrid.org/install/linux | ${token ? `IOGRID_PAIR_CODE=${token} ` : ""}sh`;
    case "win":
      return `${token ? `$env:IOGRID_PAIR_CODE='${token}'; ` : ""}iwr -useb https://iogrid.org/install/win | iex`;
  }
}

/** The system of a browser, or null for a phone and anything unknown. */
export function detectSystem(userAgent: string): SystemId | null {
  const ua = userAgent.toLowerCase();
  if (/android|iphone|ipad|ipod|mobile|cros/.test(ua)) return null;
  if (/windows/.test(ua)) return "win";
  if (/mac os x|macintosh/.test(ua)) return "mac";
  if (/linux|x11/.test(ua)) return "linux";
  return null;
}
