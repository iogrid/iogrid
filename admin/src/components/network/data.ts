"use client";

import { type Look, read, useLook } from "@/lib/look";

import { idOf, type MacList, nameOf, type Program, type Programs, useMacs, usePrograms } from "../macs/macs";

/** A list that names people looks again only when somebody asks: each look is written down. */
export const NEVER = 2 ** 31 - 1;

/** A computer that carries the VPN. What it does not measure is not there, which is something else than nothing. */
export type VpnMachine = {
  id: string;
  region: string;
  status: string;
  online: boolean;
  since: string;
  last_seen?: string;
  open: number;
  active?: number;
  connections_24h: number;
  month_bytes_in?: number;
  month_bytes_out?: number;
};

export type VpnCustomer = {
  id: string;
  open: number;
  connections_month: number;
  last: string;
  regions: string[] | null;
  month_bytes_in?: number;
  month_bytes_out?: number;
};

export type Network = { at: string; machines: VpnMachine[]; customers: VpnCustomer[] };

export type Connection = {
  id: string;
  /** Missing from a month after the end on: it is forgotten whose it was. */
  customer?: string;
  machine: string;
  region: string;
  began: string;
  ended?: string;
  why?: string;
  open: boolean;
  last_seen?: string;
  bytes_in?: number;
  bytes_out?: number;
};

/** What a computer does besides the VPN. */
export type Offer = {
  id: string;
  platforms: string[] | null;
  cannot_build?: string;
  programs?: boolean;
  ai: string[] | null;
  country?: string;
  open: number;
  orders_month: number;
  seconds_month: number;
};

export type WorkOrder = {
  id: string;
  customer: string;
  person?: string;
  machine?: string;
  kind: string;
  status: string;
  computers: number;
  ordered: string;
  began?: string;
  ended?: string;
};

export type Account = { user: string; mail: string; since: string; last?: string; workspaces: string[] | null; leaving?: boolean };
export type Act = { id: number; at: string; by: string; who?: string; act: string; said?: Record<string, unknown>; status?: number; before?: Standing; after?: Standing };
/** What an act changes, as it stood before it or stands after it. */
export type Standing = Record<string, unknown>;
export type VpnDay = { day: string; region: string; connections: number; customers: number; bytes_in: number; bytes_out: number };
export type Refusal = { day: string; region: string; why: string; times: number };
/** A network that has brought very many new numbers (vpn-svc, new_numbers.go). A network has its address. */
export type UsedUp = { of: "network" | "unknown" | "month"; network?: string; came: number; turned_away: number; since: string; last: string };
/** A network whose new free numbers are stopped. Without `until` somebody has to lift it. */
export type NetworkStop = { network: string; why: string; stopped_at: string; until: string | null };
export type WorkDay = { day: string; kind: string; orders: number; failed: number; customers: number; seconds: number };

/** How those of one kind ended that customers asked for in a time, and what misses the goal (coordinator/shared/goal). */
export type Did = {
  kind: string;
  asked: number;
  answered: number;
  none: number;
  busy: number;
  broken: number;
  late: number;
  left: number;
  first_half_ms?: number;
  first_nine_ms?: number;
  whole_half_ms?: number;
  whole_nine_ms?: number;
  misses: string[];
};
export type Goal = { kind: string; answered_percent: number; first_ms?: number; whole_ms?: number };
/** `did` and the goals come with a service that knows them; an older one leaves them out. */
type WithDid = { did?: Did[] };
export type Spans<T> = { goals?: Goal[]; spans: T[] };

/** How the VPN did in the last hours. Connected, failed and unknown are all connections; the times are in milliseconds. */
export type VpnSpan = WithDid & {
  hours: number;
  connected: number;
  failed: number;
  unknown: number;
  timed: number;
  half_ms?: number;
  nine_ms?: number;
  turned_away: Record<string, number>;
  turned_since: string;
};
/** How the builds of one kind did. The numbers after `ordered` are all of them; the times are in seconds. */
export type BuildHealth = {
  kind: string;
  ordered: number;
  succeeded: number;
  failed_theirs: number;
  failed_ours: number;
  failed_unknown: number;
  cancelled: number;
  open: number;
  wait_half_s?: number;
  wait_nine_s?: number;
  run_half_s?: number;
  run_nine_s?: number;
};
export type BuildSpan = WithDid & { hours: number; kinds: BuildHealth[] };

/** A time in it is rounded up (build-gateway/internal/ai/tally.go). */
export type AiSpan = { begin: string; hours: number; kinds: Did[] };
export type AiReport = { goals: Goal[]; spans: AiSpan[]; hours: AiSpan[]; days: AiSpan[] };

export const useNetwork = () => useLook(() => read<Network>("/api/v1/admin/network"));
export const useOffers = () => useLook(() => read<{ offers: Offer[] }>("/api/v1/admin/work/offers"));
export const useVpnDays = () => useLook(() => read<{ days: VpnDay[]; refusals?: Refusal[] }>("/api/v1/admin/network/traffic?days=30"), 300_000);
export const useWorkDays = () => useLook(() => read<{ days: WorkDay[] }>("/api/v1/admin/work/days?days=30"), 300_000);
export const useAccounts = () => useLook(() => read<{ accounts: Account[]; more: boolean }>("/api/v1/admin/people/accounts"), NEVER);
export const useActs = () => useLook(() => read<{ acts: Act[]; more: boolean }>("/api/v1/admin/acts"), NEVER);

export const useUsedUp = () => useLook(() => read<{ networks: UsedUp[]; more: boolean; stops?: NetworkStop[] }>("/api/v1/admin/network/used-up"), NEVER);

const asked = (of: Record<string, string | undefined>) => {
  const q = new URLSearchParams(Object.entries(of).filter((e): e is [string, string] => !!e[1])).toString();
  return q && `?${q}`;
};
export type Of = { customer?: string; machine?: string; open?: "yes" };
/** Without a customer, for a person who has never used it: nothing is asked. */
export const useConnections = (of: Of | null) =>
  useLook(async () => (of ? read<{ connections: Connection[]; more: boolean }>(`/api/v1/admin/network/connections${asked(of)}`) : { connections: [], more: false }), NEVER);
export const useOrders = (of: Of) => useLook(() => read<{ orders: WorkOrder[]; more: boolean }>(`/api/v1/admin/work/orders${asked(of)}`), NEVER);

/** One computer, from everything that says something about it. */
export type Computer = {
  id: string;
  name: string;
  platform?: string;
  /** What it says of its model, for its drawing. */
  model?: string;
  place: string;
  /** Undefined: no service has said whether it is there. */
  there?: boolean;
  seen?: string;
  version?: string;
  owner?: string;
  vpn?: VpnMachine;
  offer?: Offer;
  program?: Program;
};

/** How much it does for others at this moment. */
const busy = ({ vpn, offer }: Computer) => (vpn?.active ?? vpn?.open ?? 0) + (offer?.open ?? 0);

/** All computers that nobody has removed: those that are there first, of them the busy ones, then by place and name. */
export function computers(network: Network | null, offers: Offer[] | undefined, programs: Programs | null, macs: MacList | null): Computer[] {
  const by = <T extends object>(all: T[] | undefined, id: (t: T) => string) => new Map((all ?? []).map((t) => [id(t), t]));
  const vpn = by(network?.machines, (m) => m.id);
  const offer = by(offers, (o) => o.id);
  const program = by(programs?.machines, (p) => p.provider_id);
  const mac = by(macs?.macs, idOf);
  return [...new Set([...vpn.keys(), ...offer.keys(), ...program.keys(), ...mac.keys()])]
    .filter((id) => id && !mac.get(id)?.removedAt)
    .map((id): Computer => {
      const v = vpn.get(id), o = offer.get(id), p = program.get(id), m = mac.get(id);
      return {
        id,
        name: m ? nameOf(m) : p?.name || `Computer ${id.slice(0, 8)}`,
        platform: m?.hostInfo?.platform ?? p?.platform,
        model: m?.hostInfo?.model,
        place: placeName(v?.region ?? "") || countryName(o?.country ?? ""),
        there: v?.online || (p ? !p.silent : v && false),
        seen: latest(v?.last_seen, p?.seen_at, m?.lastSeenAt),
        version: p?.version || m?.hostInfo?.daemonVersion,
        owner: m?.ownerUserId?.value,
        vpn: v,
        offer: o,
        program: p,
      };
    })
    .sort((a, b) => Number(!!b.there) - Number(!!a.there) || busy(b) - busy(a) || a.place.localeCompare(b.place) || a.name.localeCompare(b.name));
}

const latest = (...times: (string | undefined)[]) =>
  times.filter((t): t is string => !!t).sort((a, b) => Date.parse(b) - Date.parse(a))[0];

export function useComputers(): { all: Computer[] | null; looks: Look<object>[]; network: Look<Network> } {
  const network = useNetwork(), offers = useOffers(), programs = usePrograms(), macs = useMacs();
  const looks = [network, offers, programs, macs] as Look<object>[];
  // Not before each has answered or failed: a computer would go from "not there" to "there" under a finger.
  const ready = looks.every((l) => l.data || l.error) && looks.some((l) => l.data);
  return { all: ready ? computers(network.data, offers.data?.offers, programs.data, macs.data) : null, looks, network };
}

const PLATFORM: Record<string, string> = { ios: "iPhone builds", android: "Android builds" };

/** What a computer does for others now, in words. */
export function does({ vpn, offer, program }: Computer): string[] {
  if (program?.stopped_at) return ["stopped by us"];
  const builds = (offer?.platforms ?? []).map((p) => PLATFORM[p] ?? `${p} builds`);
  return [
    ...(vpn?.online ? ["VPN"] : []),
    ...(offer?.cannot_build ? [] : builds),
    ...(offer?.programs ? ["programs"] : []),
    ...(offer?.ai ?? []).map((model) => `AI: ${model}`),
  ];
}

const countries = new Intl.DisplayNames("en", { type: "region" });

export function countryName(code: string): string {
  if (!/^[a-z]{2}$/i.test(code)) return "";
  try {
    return countries.of(code.toUpperCase()) ?? "";
  } catch {
    return "";
  }
}

/** "it-milan" is "Italy, Milan". A name that is made in another way stays as it is. */
export function placeName(region: string): string {
  const [, code = "", rest = ""] = region.match(/^([a-z]{2})-([a-z-]+)$/) ?? [];
  const country = countryName(code);
  if (!country || country === code.toUpperCase()) return region;
  const city = rest.split("-").map((w) => w[0]?.toUpperCase() + w.slice(1)).join(" ");
  return city === country ? country : `${country}, ${city}`;
}

/** The person behind a number: of the account itself, or of a workspace of theirs. */
export const whose = (accounts: Account[] | undefined, id: string) =>
  accounts?.find((a) => a.user === id || a.workspaces?.includes(id));

/** What nobody has measured is not zero. */
export const both = (into?: number, out?: number) => (into === undefined && out === undefined ? null : (into ?? 0) + (out ?? 0));

const KIND: Record<string, string> = { ios_build: "iPhone build", android_build: "Android build", program: "Program", bandwidth: "Proxy", gpu: "GPU" };
export const kindName = (kind: string) => KIND[kind] ?? kind.replace(/_/g, " ");

export const pageOfComputer = (id: string) => `/network/computer/${encodeURIComponent(id)}`;
export const pageOfCustomer = (id: string) => `/network/customer/${encodeURIComponent(id)}`;
