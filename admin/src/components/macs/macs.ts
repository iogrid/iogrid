"use client";

import { browserApi } from "@/lib/api";
import { answer, read, useLook } from "@/lib/look";
import type { HostInfo } from "@/lib/types";

/** A machine as ListProviders answers it: what is empty is not in it. */
export type Mac = {
  id?: { value: string };
  ownerUserId?: { value: string };
  displayName?: string;
  status?: string;
  registeredAt?: string;
  lastSeenAt?: string;
  hostInfo?: HostInfo;
  /** Whether ioGrid has looked at the machine, and what its owner has asked. */
  buildCheck?: {
    checked?: boolean;
    askedAt?: string;
    termsVersion?: string;
    answeredAt?: string;
    reason?: string;
  };
  /** Its owner has removed it from the account. */
  removedAt?: string;
};

export type MacList = {
  macs: Mac[];
  /** There are more than the list can name. */
  more: boolean;
};

/** So many the service names at once. */
export const MOST_MACS = 200;

export async function readMacs(): Promise<MacList> {
  const body = { page: { pageSize: MOST_MACS } };
  const got = answer(await browserApi().post<{ providers?: Mac[]; page?: { nextPageToken?: string } }>("/api/v1/admin/providers/list", body));
  return { macs: got.providers ?? [], more: !!got.page?.nextPageToken };
}
export const useMacs = () => useLook(readMacs);

export const idOf = (mac: Mac) => mac.id?.value ?? "";
export const nameOf = (mac: Mac) => mac.displayName || `Mac ${idOf(mac).slice(0, 8)}`;

/** Its owner waits for an answer. */
export const waits = ({ buildCheck: c, removedAt }: Mac) => !!c?.askedAt && !c.answeredAt && !c.checked && !removedAt;
export const waiting = (macs: Mac[]) =>
  macs.filter(waits).sort((a, b) => Date.parse(a.buildCheck!.askedAt!) - Date.parse(b.buildCheck!.askedAt!));

/** What the program of a machine said last, and what we want there (docs/adr/0012). */
export type Program = {
  provider_id: string;
  name: string;
  platform: string;
  version: string;
  state: string;
  since?: string;
  customers: number;
  why?: string;
  seen_at: string;
  /** Nothing heard for five minutes. */
  silent: boolean;
  always: boolean;
  pressed: boolean;
  wanted?: { version: string; way?: string; by?: string };
  refused: boolean;
  /** Since when one of us has stopped the computer, and why. */
  stopped_at?: string;
  stopped_why?: string;
  /** One that we have stopped, of the same owner, and this one came after it. */
  like_stopped?: { provider_id: string; name: string; stopped_at: string; stopped_why: string; same_name: boolean; same_address: boolean };
};

export type Way = "offer" | "self" | "must";

/** Who has ordered which version, for whom and why. */
export type Order = {
  at: string;
  by: string;
  reason: string;
  version: string;
  way: Way;
  share: number;
  machines: string[] | null;
  every_system: boolean;
  due?: string;
  now?: boolean;
  what: string;
  /** Something was against it. */
  insist?: boolean;
};

export type Programs = { machines: Program[]; orders?: Order[]; log?: Order[]; versions?: Record<string, number> };

export const PROGRAMS = "/api/v1/admin/programs";
export const usePrograms = (every?: number) => useLook(() => read<Programs>(PROGRAMS), every);

/** The newest first. */
export const newer = (a: string, b: string) => b.localeCompare(a, undefined, { numeric: true });
