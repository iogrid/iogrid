import { MAC_NEEDS } from "@/content/products";
import { formatMoment, protoTimestampToMillis } from "@/lib/format";
import { schedulerStateShortName } from "@/lib/proto-enum";
import type { GetCurrentStateResponse, ProviderRef } from "@/lib/types";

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

/** The work that is paid and that the owner has switched on. */
export const paidWork = ({ capabilities: can }: ProviderRef): string[] => [
  ...(can?.iosBuildEnabled ? ["builds of iPhone apps", "phones in the browser"] : []),
  ...(can?.androidBuildEnabled ? ["builds of Android apps"] : []),
];

/**
 * Whether customers use its internet line. Its program always reports BANDWIDTH; an owner who
 * lends none has set the monthly limit to 0, and then it says from the first byte on that the
 * limit is reached. The program counts in whole GB.
 */
export function lendsTraffic(p: ProviderRef, state?: GetCurrentStateResponse | null): boolean {
  const limitIsZero =
    schedulerStateShortName(state?.state) === "PAUSED_BANDWIDTH_CAP" && traffic(state) < 1e9;
  return !limitIsZero && !!p.capabilities?.supportedWorkloadTypes?.includes("WORKLOAD_TYPE_BANDWIDTH");
}

/** Why this Mac cannot build apps, or nothing. The installer says the same. */
function cannotBuild({
  hostInfo: host,
}: ProviderRef): Pick<MachineNow, "why" | "next" | "switchOn"> | undefined {
  const { memory, macos } = MAC_NEEDS;
  const other = `Only another Mac can earn, with an Apple chip and ${memory} GB of memory or more.`;
  if (host?.architecture === "ARCHITECTURE_AMD64") {
    return { why: "It cannot build apps: that needs a Mac with an Apple chip.", next: other };
  }
  const mib = Number(host?.totalMemoryMib ?? 0);
  if (mib > 0 && mib < memory * 1024) {
    return {
      why: `It cannot build apps: it has ${Math.floor(mib / 1024)} GB of memory, and ${memory} are needed.`,
      next: other,
    };
  }
  const version = Number(/^macOS (\d+)/.exec(host?.osVersion ?? "")?.[1] ?? macos);
  if (version < macos) {
    return {
      why: `It cannot build apps: it has macOS ${version}, and ${macos} or newer is needed.`,
      next: "Update macOS, then run this on the Mac to switch building on:",
      switchOn: true,
    };
  }
}

/** Bytes that the program has counted this month. */
export const traffic = (state?: GetCurrentStateResponse | null) =>
  Number(state?.usage?.bandwidthUsedBytesThisMonth ?? 0);

export interface MachineNow {
  label: string;
  tone: "good" | "waits" | "bad" | "neutral";
  /** What customers can use it for now. */
  can?: string;
  /** What is missing: why it takes nothing, or earns nothing. */
  why?: string;
  /** What its owner does next. */
  next?: string;
  /** The next step is to run the installer with a yes to builds. */
  switchOn?: boolean;
}

const NOT_PAID = "internet traffic, which is not paid yet";

/**
 * What the machine can do now, what is missing and what comes next. The limits of the program (traffic, processors,
 * memory, hours, somebody at the machine) hold back no build and no phone, so they are no
 * pause here (why_paused in daemon/crates/core/src/lib.rs). Only a pause that somebody has
 * set is one, and it arrives as UNSPECIFIED: the enum has no value for it.
 */
export function machineNow(
  p: ProviderRef,
  state: GetCurrentStateResponse | null | undefined,
  nowMs = Date.now(),
): MachineNow {
  if (p.status === "PROVIDER_STATUS_SUSPENDED" || p.status === "PROVIDER_STATUS_DEACTIVATED") {
    return {
      label: "Stopped by iogrid",
      tone: "bad",
      why: "It gets no orders. Please write to support@iogrid.org.",
    };
  }
  const heard = protoTimestampToMillis(p.lastSeenAt);
  if (heard === null || nowMs - heard > SILENT_MS) {
    return {
      label: heard === null
        ? "Not reachable"
        : `Not reachable since ${formatMoment(new Date(heard).toISOString())}`,
      tone: "bad",
      why: "It gets no orders. Is it switched on, awake and online?",
      next: isMac(p)
        ? "The program starts by itself with the Mac. If FileVault is on, somebody has to type the password first. If you have removed the program, there is nothing to do."
        : "The program starts by itself with the machine. If you have removed it, there is nothing to do.",
    };
  }
  if (state && (schedulerStateShortName(state.state) ?? "UNSPECIFIED") === "UNSPECIFIED") {
    return {
      label: "Paused",
      tone: "waits",
      why: "It was paused on the machine itself. To go on, run there: iogridd resume",
    };
  }
  if (!p.capabilities?.supportedWorkloadTypes?.length) {
    return {
      label: "Connected",
      tone: "neutral",
      why: "The program on it has not said yet what it can do. That takes about a minute.",
    };
  }
  const paid = paidWork(p);
  const lends = lendsTraffic(p, state);
  if (paid.length > 0) {
    return {
      label: "Online",
      tone: "good",
      can: `Customers can use it for ${listed(paid)}${lends ? `, and for ${NOT_PAID}` : ""}.`,
      // The server does not say here how far it is, nor whether it has been checked.
      why: "After your yes it prepares itself for an hour or more, and gets no order before that. Private apps and phones come only after ioGrid has checked it.",
      next: "To see how far it is, run there: iogridd status",
    };
  }
  const nothing = lends
    ? { label: "Online, earns nothing", can: `Customers can use it for ${NOT_PAID}.` }
    : { label: "Takes no orders", can: "Its limit for internet traffic is 0." };
  if (!isMac(p)) {
    return {
      ...nothing,
      tone: "waits",
      why: `Today only a Mac earns, with an Apple chip and ${MAC_NEEDS.memory} GB of memory or more.`,
    };
  }
  return {
    ...nothing,
    tone: "waits",
    ...(cannotBuild(p) ?? {
      why: "Building apps for customers is switched off on it. That is the work that is paid.",
      next: "To switch it on, run this on the Mac:",
      switchOn: true,
    }),
  };
}

/** "a", "a and b", "a, b and c". */
function listed(all: string[]): string {
  return all.length < 2 ? all.join("") : `${all.slice(0, -1).join(", ")} and ${all.at(-1)}`;
}
