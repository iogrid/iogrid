import { MAC_NEEDS } from "@/content/products";
import { protoTimestampToMillis } from "@/lib/format";
import { addsAndroid, stepOf, type Step } from "@/lib/getting-ready";
import { schedulerStateShortName } from "@/lib/proto-enum";
import { type Space, tooLittle } from "@/lib/space";
import type { GetCurrentStateResponse, MachineProgram, MacSays, ProviderRef } from "@/lib/types";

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

/** The work that is paid, and that the owner has switched on at the Mac. */
export const doesPhones = ({ capabilities: can }: ProviderRef) => ({ iphone: !!can?.iosBuildEnabled, android: !!can?.androidBuildEnabled });

/** Whether its program is from before 0.1.7, which brought a switch for each service. */
export const isOlder = (p: ProviderRef): boolean =>
  /^0\.(0|1\.[0-6])(?!\d)/.test(p.hostInfo?.daemonVersion ?? "");

/** Whether it is from before 0.1.9: such a one runs nothing on a Mac that is too small for builds. */
const isBeforeSmallMacs = (p: ProviderRef): boolean => /^0\.(0|1\.[0-8])(?!\d)/.test(p.hostInfo?.daemonVersion ?? "");

/** Bytes that the program has counted this month. */
export const traffic = (state?: GetCurrentStateResponse | null) =>
  Number(state?.usage?.bandwidthUsedBytesThisMonth ?? 0);

/**
 * Whether others can use its internet connection. A monthly limit of 0 holds them off too: then the
 * program says from the first byte on that the limit is reached. It counts in whole GB.
 */
export function sharesConnection(p: ProviderRef, state?: GetCurrentStateResponse | null): boolean {
  const limitIsZero = schedulerStateShortName(state?.state) === "PAUSED_BANDWIDTH_CAP" && traffic(state) < 1e9;
  return !limitIsZero && !!p.capabilities?.supportedWorkloadTypes?.includes("WORKLOAD_TYPE_BANDWIDTH");
}

/** The kinds of work that ioGrid holds it to, whatever its program says. Undefined: there is no such limit. */
export const onlyOf = (p: ProviderRef): string[] | undefined => (p.onlyKinds ? (p.onlyKinds.kinds ?? []) : undefined);
/** Whether the limit leaves this kind of work. */
export const leaves = (only: string[] | undefined, kind: "IOS_BUILD" | "ANDROID_BUILD" | "BANDWIDTH") => !only || only.includes(`WORKLOAD_TYPE_${kind}`);

/** What a machine has not, and phones and app builds need. */
export interface Lacks {
  needs: string;
  /** What it has instead of it. */
  has: string;
  /** Its owner can change that, and then switch it on. */
  soon?: boolean;
}

/** In MiB, or 0. */
const memoryOf = (p: ProviderRef) => Math.ceil(Number(p.hostInfo?.totalMemoryMib ?? 0) / 1024) * 1024;

/**
 * A Mac that runs Android phones and nothing else, because of its memory: "today", or only with a "newer"
 * program than it has.
 */
export function phonesAlone(p: ProviderRef): "today" | "newer" | undefined {
  const mib = memoryOf(p);
  if (mib === 0 || mib >= MAC_NEEDS.memory * 1024 || lacks(p)) return undefined;
  return isBeforeSmallMacs(p) ? "newer" : "today";
}

/** The program has the same limits, and so has the installer. */
export function lacks(p: ProviderRef): Lacks | undefined {
  const host = p.hostInfo;
  const { phones, macos } = MAC_NEEDS;
  if (!isMac(p)) return { needs: "a Mac with an Apple chip", has: "is none" };
  if (host?.architecture === "ARCHITECTURE_AMD64") return { needs: "an Apple chip", has: "has none" };
  const mib = memoryOf(p);
  if (mib > 0 && mib < phones.memory * 1024) return { needs: `${phones.memory} GB of memory`, has: `has ${Math.floor(mib / 1024)}` };
  const version = Number(/^macOS (\d+)/.exec(host?.osVersion ?? "")?.[1] ?? macos);
  if (version < macos) return { needs: `macOS ${macos} or newer`, has: `has ${version}`, soon: true };
}

/**
 * What a machine does now, in one word. The words that its owner reads are found in one place
 * (lib/home/macs.ts), the same for the bar, Home, the list and its page.
 *
 * "off": the work that is paid is switched off on it. "starts": it has not said enough yet. "changes": it takes
 * over what its owner has chosen, or a new version. "old": it needs a new version first. "full": its disk is.
 * "refused": it cannot work, and says why. "stopped": by ioGrid.
 */
export type MacState =
  | "stopped" | "silent" | "paused" | "starts" | "old" | "changes" | "full" | "prepares" | "refused" | "checked" | "waits" | "small" | "off";

/** Who has paused it. Each of the two ends where it began. */
export interface Paused {
  /** On this website, and when that was. */
  here: boolean;
  at?: string;
  /** At the machine itself. */
  there: boolean;
  /** `there` is only what its state looks like, and not what it says: see pausedBy. */
  unnamed?: boolean;
}

export interface MachineNow {
  state: MacState;
  paused?: Paused;
  /** Why it is so, where the word alone does not say it. */
  why?: string;
  /** Too little room on its disk: for all, and then it is "full", or for the iPhone alone. */
  space?: Space;
  /** What it does while it gets ready. */
  doing?: Step;
  /** It is ready for one thing already, and gets another ready. */
  adds?: boolean;
  lacks?: Lacks;
}

/** What a Mac says when it takes nothing new because of a new version, or of a new choice (renewal.rs). */
export const UPDATES = "preparing: it updates itself when the last customer has ended";
export const CHANGES = "preparing: it takes over your new choice when the last customer has ended";

/** What workloads-svc says for a machine that its owner has paused on the website (builds.go). */
export const PAUSED_HERE = "you have paused this machine on the website";

/** The same in the words of the program, which hears of it with a heartbeat (why_paused in daemon/crates/core/src/lib.rs). */
const PAUSED_BY_US = "iogrid has paused this machine";
/** And what the program says of a pause at the machine itself. */
const PAUSED_THERE = "you have paused this machine";

const ofTheWebsite = (words?: string) => words === PAUSED_HERE || words === PAUSED_BY_US;

/** The website has ended its pause, and the machine has not asked for work since. */
export const GOES_ON = "It goes on in a few seconds.";

/**
 * Whose pause it is. The server of the website keeps its own, in `program`. Of the other one the machine tells
 * in words, when it asks for work. Its state does not tell them apart: programs until 0.1.7 send UNSPECIFIED for
 * both. So the state counts only for a machine without words, and while there is no pause of the website.
 */
function pausedBy(state: GetCurrentStateResponse | null | undefined, says?: MacSays | null, program?: MachineProgram): Paused | undefined {
  const here = program ? !!program.paused_at : ofTheWebsite(says?.cannot_build);
  if (says) {
    const there = says.cannot_build === PAUSED_THERE;
    return here || there ? { here, at: program?.paused_at, there } : undefined;
  }
  if (here) return { here, at: program?.paused_at, there: false };
  const unnamed = !!state && (schedulerStateShortName(state.state) ?? "UNSPECIFIED") === "UNSPECIFIED";
  return unnamed ? { here, there: true, unnamed } : undefined;
}

/**
 * What the machine does now. The limits of the program (traffic, processors, memory, hours, somebody at the
 * machine) hold back no build and no phone, so they are no pause here (why_paused in daemon/crates/core/src/lib.rs).
 *
 * `says` is what a Mac said when it last asked for work: null when it has not asked, undefined
 * when that is not known.
 */
export function machineNow(
  p: ProviderRef,
  state: GetCurrentStateResponse | null | undefined,
  nowMs = Date.now(),
  says?: MacSays | null,
  program?: MachineProgram,
): MachineNow {
  const paused = pausedBy(state, says, program);
  if (isStopped(p)) return { state: "stopped" };
  if (program?.stopped_at) return { state: "stopped", why: program.stopped_why };
  const heard = protoTimestampToMillis(p.lastSeenAt);
  if (heard === null || nowMs - heard > SILENT_MS) return { state: "silent", paused };
  if (paused) return { state: "paused", paused };
  // One that has reported in and can do nothing has nothing switched on.
  if (!p.capabilities?.supportedWorkloadTypes?.length && !p.hostInfo?.daemonVersion) {
    return { state: "starts", why: "In about a minute it says what it can do." };
  }
  if (program?.refused) return { state: "old", why: program.wanted?.version };
  const { iphone, android } = doesPhones(p);
  if (iphone || android) return atWork(p, says);
  const lack = lacks(p);
  const only = onlyOf(p);
  // Its owner can switch on the builds that its limit leaves, and nothing else: one for phones alone has none.
  const could = !only || (!phonesAlone(p) && (leaves(only, "ANDROID_BUILD") || leaves(only, "IOS_BUILD")));
  return { state: could && (!lack || lack.soon) ? "off" : "small", lacks: lack };
}

const LAST_WORK = "A build there goes to its end, and an open phone closes within some minutes.";

/** One that may do paid work: what it says of itself, and whether ioGrid has looked at it. */
function atWork(p: ProviderRef, says?: MacSays | null): MachineNow {
  if (says === undefined) return { state: "starts", why: "What it does right now does not answer. We ask again." };
  if (says === null) return { state: "starts", why: "It has not asked for work in the last minutes. After a start that takes about a minute." };
  // One that is paused or takes a new version also says that its phones are to move, so that comes last.
  if (ofTheWebsite(says.cannot_build)) return { state: "starts", why: GOES_ON };
  if (says.cannot_build === UPDATES) return { state: "changes", why: `${LAST_WORK} Then it takes its new version.` };
  if (says.renews || says.cannot_build === CHANGES) return { state: "changes", why: `${LAST_WORK} Then it starts again with what you have chosen.` };
  const full = tooLittle(says.cannot_build);
  if (full) return { state: "full", space: full };
  const version = /^preparing: it needs version (\S+) of/.exec(says.cannot_build)?.[1];
  if (version) return { state: "old", why: version };
  const [, first, doing] = /^preparing: (this Mac has no image yet: )?(.*)/s.exec(says.cannot_build) ?? [];
  if (doing !== undefined) return { state: "prepares", doing: stepOf(doing), adds: !first };
  if (says.cannot_build) return { state: "refused", why: says.cannot_build };
  // It goes on with Android while the iPhone waits for room.
  const space = tooLittle(says.cannot_fetch) ?? undefined;
  // Before ioGrid has looked at it, it gets neither private apps nor phones.
  return { state: p.buildCheck && !p.buildCheck.checked ? "checked" : "waits", space, adds: addsAndroid(says.cannot_fetch) };
}

/** "a", "a and b", "a, b and c". */
export function listed(all: string[]): string {
  return all.length < 2 ? all.join("") : `${all.slice(0, -1).join(", ")} and ${all.at(-1)}`;
}
