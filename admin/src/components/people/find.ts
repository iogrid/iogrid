"use client";

import { browserApi } from "@/lib/api";
import { answer } from "@/lib/look";

/** Who is behind an address, as identity-svc says it: each only where it is so, nothing for one that is not known. */
export interface Found {
  user?: string;
  /** The oldest workspace of this person's own, with the balance. */
  workspace?: string;
  /** This address may sign in while ioGrid is closed. */
  invited?: boolean;
  /** When the account was made; without one, when the invitation was. */
  since?: string;
}

/** Looks for exactly this address. It goes in the body, never in an address of ours. */
export const findPerson = async (mail: string) => answer(await browserApi().post<Found>("/api/v1/admin/people/find", { mail }));

/*
 * What somebody has typed, and which address a number belongs to, is kept in the memory of this one page load and
 * nowhere else: not in the address of a page, which stands in histories and logs, and not in the browser's storage.
 */
let typed = "";
const known = new Map<string, Found & { mail: string }>();

export const search = {
  /** For the next page, which asks for it once. */
  carry: (text: string) => void (typed = text),
  take: () => {
    const text = typed;
    typed = "";
    return text;
  },
};

export const remember = (mail: string, found: Found) => {
  for (const id of [found.user, found.workspace]) if (id) known.set(id, { ...found, mail });
};
export const recall = (...ids: (string | undefined)[]) => ids.map((id) => id && known.get(id)).find(Boolean) || undefined;

/** The page of a person or of a balance. It has numbers in its address and nothing else. */
export function pageOf({ user, workspace }: { user?: string; workspace?: string }) {
  const q = new URLSearchParams();
  if (user) q.set("u", user);
  if (workspace) q.set("b", workspace);
  return `/people/person?${q}`;
}
export const pageOfMac = (id: string) => `/people/macs/${encodeURIComponent(id)}`;
