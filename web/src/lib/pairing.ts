/**
 * Adding a machine (#859): the one install command per system, and how the
 * website recognises the machine in the owner's provider list. No DOM here.
 */
import type { PairingToken, ProviderRef } from "@/lib/types";

export type SystemId = "mac" | "linux" | "win";

export const SYSTEMS: ReadonlyArray<{
  id: SystemId;
  label: string;
  /** Where the command is pasted. */
  shell: string;
  /** What the system asks for on the way. */
  rights: string;
}> = [
  {
    id: "mac",
    label: "macOS",
    shell: "Terminal",
    rights: "The installer asks for your Mac password when it needs it.",
  },
  {
    id: "linux",
    label: "Linux",
    shell: "a terminal",
    rights: "sudo asks for your password.",
  },
  {
    id: "win",
    label: "Windows",
    shell: "PowerShell",
    rights: "Windows asks once whether the installer may make changes.",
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
      return `curl -fsSL https://iogrid.org/install/linux | sudo ${token ? `IOGRID_PAIR_CODE=${token} ` : ""}sh`;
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

/** The state of my machines when the command was made. Times are the server's. */
export interface Baseline {
  issuedAt: number;
  lastSeen: ReadonlyMap<string, number>;
}

export function baseline(
  machines: readonly ProviderRef[],
  token: PairingToken,
): Baseline {
  return {
    issuedAt: Date.parse(token.expires_at) - token.expires_in * 1000,
    lastSeen: new Map(machines.map((m) => [m.id?.value ?? "", seen(m)])),
  };
}

/** What the page knows about the machine it is waiting for. */
export interface FoundMachine {
  id: string;
  name: string;
  /** false: it existed before the command and has come back. */
  isNew: boolean;
  /** lastSeenAt at first sight. */
  firstSeen: number;
  /** The program has reported in after the pairing. */
  online: boolean;
}

/** A machine silent for this long counts as off (a heartbeat comes every 5 s). */
const OFF_AFTER_MS = 60_000;
/** Pairing writes registeredAt and lastSeenAt at almost the same time. */
const SAME_MOMENT_MS = 1_000;

/**
 * Looks for the machine that ran the command: one that was not in the list, or
 * else one that was off and is back (a machine keeps its id when it is paired
 * again). Pairing itself sets lastSeenAt, so "online" needs a later heartbeat.
 */
export function findMachine(
  machines: readonly ProviderRef[],
  before: Baseline,
  previous: FoundMachine | null,
): FoundMachine | null {
  const candidates = machines.filter((m) => {
    if (!m.id?.value) return false;
    const known = before.lastSeen.get(m.id.value);
    return (
      known === undefined ||
      (known < before.issuedAt - OFF_AFTER_MS && seen(m) > before.issuedAt)
    );
  });
  const isNew = (m: ProviderRef) => !before.lastSeen.has(m.id!.value);
  const machine = candidates.find(isNew) ?? candidates[0];
  if (!machine) return null;

  const id = machine.id!.value;
  const again = previous?.id === id ? previous : null;
  const firstSeen = again?.firstSeen ?? seen(machine);
  const pairedAt = isNew(machine)
    ? Date.parse(machine.registeredAt ?? "") || firstSeen
    : firstSeen;
  return {
    id,
    name: machine.displayName?.trim() || `machine ${id.slice(0, 8)}`,
    isNew: isNew(machine),
    firstSeen,
    online: (again?.online ?? false) || seen(machine) - pairedAt > SAME_MOMENT_MS,
  };
}

function seen(m: ProviderRef): number {
  return Date.parse(m.lastSeenAt ?? "") || 0;
}
