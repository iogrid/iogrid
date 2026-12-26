import { MAC_NEEDS, OWNER_MINUTE, OWNER_PHONE, tooSmall } from "@/content/products";
import { formatSince, protoTimestampToMillis } from "@/lib/format";
import { schedulerStateShortName } from "@/lib/proto-enum";
import { COUNTS_DOWN, makeRoom, tooLittle } from "@/lib/space";
import type { GetCurrentStateResponse, MacSays, ProviderRef } from "@/lib/types";

/** The program reports every 5 seconds. providers-svc waits as long (homeaddr.HeardWithin). */
const SILENT_MS = 5 * 60_000;

const KINDS: Record<string, string> = {
  PLATFORM_MACOS: "Mac",
  PLATFORM_LINUX: "Linux computer",
  PLATFORM_WINDOWS: "Windows PC",
};

export const isMac = (p: ProviderRef) => p.hostInfo?.platform === "PLATFORM_MACOS";

/**
 * A name its owner knows it by. The program reports the host name; one that a network
 * gave ("ip-10-0-0-7.example.internal") tells him nothing, so it is only the small print.
 */
export function machineName(p: ProviderRef): { name: string; technical?: string } {
  const reported = p.displayName?.trim() ?? "";
  // A second machine with the same name has " (2)" behind it.
  const name = reported.replace(/\.(?:local|lan|home)(?=$| \(\d+\)$)/i, "");
  if (name && !/^(?:ip-\d\S*|\S+\.\S+)(?: \(\d+\))?$/i.test(name)) return { name };
  const kind = KINDS[p.hostInfo?.platform ?? ""] ?? "Your machine";
  const chip = /^Apple (M\d.*)/.exec(p.hostInfo?.cpuModel ?? "")?.[1];
  return { name: chip ? `${kind} with ${chip}` : kind, technical: reported || undefined };
}

/** ioGrid has stopped it. Its owner cannot undo that. */
export const isStopped = (p: ProviderRef) =>
  p.status === "PROVIDER_STATUS_SUSPENDED" || p.status === "PROVIDER_STATUS_DEACTIVATED";

/** The work that is paid and that the owner has switched on. */
export const paidWork = ({ capabilities: can }: ProviderRef): string[] => [
  ...(can?.iosBuildEnabled ? ["builds of iPhone apps", "phones in the browser"] : []),
  ...(can?.androidBuildEnabled ? ["builds of Android apps"] : []),
];

/** Whether its program is from before 0.1.7, which brought a switch for each service. */
export const isOlder = (p: ProviderRef): boolean =>
  /^0\.(0|1\.[0-6])(?!\d)/.test(p.hostInfo?.daemonVersion ?? "");

/** Whether its program says that customers use its internet connection. */
export const sharesConnection = (p: ProviderRef): boolean =>
  !!p.capabilities?.supportedWorkloadTypes?.includes("WORKLOAD_TYPE_BANDWIDTH");

/**
 * Whether customers really can. A monthly limit of 0 holds them off too: then the program says
 * from the first byte on that the limit is reached. It counts in whole GB.
 */
export function lendsTraffic(p: ProviderRef, state?: GetCurrentStateResponse | null): boolean {
  const limitIsZero =
    schedulerStateShortName(state?.state) === "PAUSED_BANDWIDTH_CAP" && traffic(state) < 1e9;
  return !limitIsZero && sharesConnection(p);
}

/** What it lacks for paid work. One that shares its connection is not only ready for that. */
const lacking = (p: ProviderRef, needs: string) =>
  sharesConnection(p) ? `Building apps and running phones needs ${needs}. Today it earns nothing.` : tooSmall(needs);

/** What a Mac is that is too small to build apps, or nothing. The installer says the same. */
function small(p: ProviderRef): Omit<MachineNow, "can"> | undefined {
  const host = p.hostInfo;
  const { memory, macos } = MAC_NEEDS;
  const it = { state: "small", label: "Connected", tone: "neutral" } as const;
  if (host?.architecture === "ARCHITECTURE_AMD64") {
    return { ...it, why: lacking(p, "an Apple chip, and this Mac has none"), other: true };
  }
  const mib = Number(host?.totalMemoryMib ?? 0);
  if (mib > 0 && mib < memory * 1024) {
    return {
      ...it,
      why: lacking(p, `${memory} GB of memory, and this Mac has ${Math.floor(mib / 1024)}`),
      other: true,
    };
  }
  const version = Number(/^macOS (\d+)/.exec(host?.osVersion ?? "")?.[1] ?? macos);
  if (version < macos) {
    return {
      ...it,
      state: "off",
      why: lacking(p, `macOS ${macos} or newer, and this Mac has ${version}`),
      next: "To let it build apps: update macOS, then run this on the Mac:",
      switchOn: true,
    };
  }
}

/** Bytes that the program has counted this month. */
export const traffic = (state?: GetCurrentStateResponse | null) =>
  Number(state?.usage?.bandwidthUsedBytesThisMonth ?? 0);

/**
 * The same in one word, for the places that show it in a few: the bar, Home and the list.
 * "off": the work that is paid is switched off on it. "starts": it has not said enough yet.
 */
export type MacState = "refused" | "silent" | "paused" | "starts" | "prepares" | "checked" | "waits" | "small" | "off";

export interface MachineNow {
  state: MacState;
  label: string;
  tone: "good" | "waits" | "bad" | "neutral";
  /** It does not report: switched off, asleep, offline or gone. */
  off?: boolean;
  /** Customers can use it now for all that it does. */
  ready?: boolean;
  /** What customers can use it for now. */
  can?: string;
  /** What is missing: why it takes nothing, or earns nothing. */
  why?: string;
  /** What its owner does next. */
  next?: string;
  /** Today only another machine can earn. */
  other?: boolean;
  /** The next step is to run the installer with a yes to builds. */
  switchOn?: boolean;
}

/** What a Mac says when it takes nothing new because of a new version (renewal.rs). */
export const UPDATES = "it updates itself when the last customer has ended";

const NOT_PAID = "internet traffic, which is not paid yet";

/**
 * What the machine can do now, what is missing and what comes next. The limits of the program (traffic, processors,
 * memory, hours, somebody at the machine) hold back no build and no phone, so they are no
 * pause here (why_paused in daemon/crates/core/src/lib.rs). Only a pause that somebody has
 * set is one, and it arrives as UNSPECIFIED: the enum has no value for it.
 *
 * `says` is what a Mac said when it last asked for work: null when it has not asked, undefined
 * when that is not known.
 */
export function machineNow(
  p: ProviderRef,
  state: GetCurrentStateResponse | null | undefined,
  nowMs = Date.now(),
  says?: MacSays | null,
): MachineNow {
  if (isStopped(p)) {
    return {
      state: "refused",
      label: "Stopped by iogrid",
      tone: "bad",
      why: "It gets no orders. Please write to support@iogrid.org.",
    };
  }
  const heard = protoTimestampToMillis(p.lastSeenAt);
  if (heard === null || nowMs - heard > SILENT_MS) {
    return {
      state: "silent",
      label: heard === null ? "Not seen yet" : `Off or offline since ${formatSince(heard, nowMs)}`,
      tone: "neutral",
      off: true,
      why: "It gets no orders. Is it switched on, awake and online?",
      next: isMac(p)
        ? "The program starts by itself with the Mac. If FileVault is on, somebody has to type the password first. If you have removed the program, remove the machine here too."
        : "The program starts by itself with the machine. If you have removed it, remove the machine here too.",
    };
  }
  if (state && (schedulerStateShortName(state.state) ?? "UNSPECIFIED") === "UNSPECIFIED") {
    return {
      state: "paused",
      label: "Paused",
      tone: "waits",
      why: "It was paused on the machine itself. To go on, run there: iogridd resume",
    };
  }
  // One that has reported in and can do nothing has nothing switched on.
  if (!p.capabilities?.supportedWorkloadTypes?.length && !p.hostInfo?.daemonVersion) {
    return {
      state: "starts",
      label: "Connected",
      tone: "neutral",
      why: "The program on it has not said yet what it can do. That takes about a minute.",
    };
  }
  const paid = paidWork(p);
  const lends = lendsTraffic(p, state);
  if (paid.length > 0) {
    // Before ioGrid has checked it, it gets neither private apps nor phones.
    const checked = p.buildCheck?.checked || !p.buildCheck;
    const work = checked ? listed(paid) : "builds of apps whose code is public";
    const can = `Customers can use it for ${work}${lends ? `, and for ${NOT_PAID}` : ""}.`;
    if (says === undefined) {
      return {
        state: "starts",
        label: "Online",
        tone: "good",
        can,
        why: "After your yes it prepares itself for an hour or more, and gets no order before that.",
        next: "To see how far it is, run there: iogridd status",
      };
    }
    if (says === null) {
      return {
        state: "starts",
        label: "Online, takes no orders yet",
        tone: "waits",
        why: "It has not asked for work in the last minutes. After a start that takes about a minute.",
        next: "If it stays so, run there: iogridd status",
      };
    }
    if (says.renews) {
      return {
        state: "starts",
        label: "Takes over your change",
        tone: "waits",
        why: "The last build there goes to its end, and open phones are saved. Until then it gets nothing new.",
        next: "Then the program starts again with what you have chosen.",
      };
    }
    if (says.cannot_build === UPDATES) {
      return {
        state: "starts",
        label: "Updates itself",
        tone: "waits",
        why: "What runs there goes to its end. Until then it gets nothing new.",
      };
    }
    const space = tooLittle(says.cannot_build);
    if (space) {
      return { state: "refused", label: "Needs more room", tone: "waits", why: makeRoom(space), next: COUNTS_DOWN };
    }
    const preparing = /^preparing: (.*)/s.exec(says.cannot_build)?.[1];
    if (preparing) {
      return {
        state: "prepares",
        label: "Prepares itself",
        tone: "waits",
        why: "It gets ready for its first orders by itself. That takes an hour or more. Leave it switched on and awake.",
        next: `What it says now: ${preparing}`,
      };
    }
    if (says.cannot_build) {
      return {
        state: says.cannot_build.startsWith("you have paused") ? "paused" : "refused",
        label: "Cannot take orders",
        tone: "bad",
        why: `What it says: ${says.cannot_build}`,
        next: "It tries again by itself. To read more, run there: iogridd status",
      };
    }
    // It goes on with Android while the iPhone waits.
    const waits = tooLittle(says.cannot_fetch);
    if (waits) {
      return {
        state: checked ? "waits" : "checked",
        label: checked ? "Ready for Android" : "Ready for public builds",
        tone: checked ? "good" : "waits",
        ready: checked,
        why: `Android works. The iPhone has no room yet. ${makeRoom(waits)}`,
        next: COUNTS_DOWN,
      };
    }
    return {
      state: checked ? "waits" : "checked",
      label: checked ? "Ready for orders" : "Ready for public builds",
      tone: checked ? "good" : "waits",
      ready: checked,
      can,
      why: checked
        ? `A build earns you ${OWNER_MINUTE} a minute. A phone earns you ${OWNER_PHONE}.`
        : `A build earns you ${OWNER_MINUTE} a minute.`,
    };
  }
  // An older program lets traffic through without a switch.
  const can = lends ? `Customers can use it for ${NOT_PAID}.` : undefined;
  if (!isMac(p)) {
    return {
      state: "small",
      label: "Connected",
      tone: "neutral",
      can,
      why: lacking(p, "a Mac with an Apple chip, and this is none"),
      other: true,
    };
  }
  const tooLittleOfAMac = small(p);
  if (tooLittleOfAMac) return { can, ...tooLittleOfAMac };
  return {
    state: "off",
    label: lends ? "Online, earns nothing" : "Takes no orders",
    can: can ?? "Customers cannot use it: nothing is switched on.",
    tone: "waits",
    why: "Building apps for customers is switched off on it. That is the work that is paid.",
    next: isOlder(p)
      ? "To switch it on, run this on the Mac:"
      : "To switch it on, click the ioGrid icon at the top of its screen. Without the icon, run this on the Mac:",
    switchOn: true,
  };
}

/** "a", "a and b", "a, b and c". */
export function listed(all: string[]): string {
  return all.length < 2 ? all.join("") : `${all.slice(0, -1).join(", ")} and ${all.at(-1)}`;
}
