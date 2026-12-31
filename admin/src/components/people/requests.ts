"use client";

import { read, useLook } from "@/lib/look";
import { count } from "@/lib/words";

import { NEVER } from "../network/data";

/** One thing that was done about a request. Nobody in `who`: the person did it, or it went by itself. */
export type Step = { at: string; who: string | null; what: string; note: string };

/** Somebody wants to see what we keep about them, or that we erase it. identity-svc has the register. */
export type DataRequest = {
  id: string;
  user: string;
  /** Null once the person is erased. */
  mail: string | null;
  wants: "see" | "erase";
  /** `set`: the account is deleted at `deleted_at`. The last four are its end. */
  state: "open" | "set" | "erasing" | "answered" | "erased" | "refused" | "withdrawn";
  /** Days, without a time. */
  arrived_on: string;
  due_on: string;
  noted_at: string;
  ended_at: string | null;
  deleted_at: string | null;
  /** What stood in the way when the account was to be deleted, one word. */
  held: string;
  files: number;
  steps: Step[] | null;
};

export const REQUESTS = "/api/v1/admin/requests";

/** All of them, the one that is due first on top. They have addresses, so each look is written down. */
export const useRequests = (every = NEVER) => useLook(() => read<{ requests: DataRequest[] }>(REQUESTS), every);

export const pathOf = (user: string) => `/api/v1/admin/people/${encodeURIComponent(user)}/requests`;
export const useRequestsOf = (user: string) => useLook(() => read<{ open: number; requests: DataRequest[] }>(pathOf(user)), NEVER);

/** Those that need one of us: a deletion that runs goes by itself, unless something stands in its way. */
export const needing = (all: DataRequest[]) => all.filter((r) => r.state === "open" || (r.state === "set" && r.held !== ""));

/** "29 Dec 2026" of "2026-12-29". A day is the same everywhere. */
export const dayName = (day: string) => new Date(`${day}T00:00:00Z`).toLocaleDateString("en-GB", { dateStyle: "medium", timeZone: "UTC" });
export const today = (now = Date.now()) => new Date(now).toISOString().slice(0, 10);

export const WANTS = { see: "Wants to see their data", erase: "Wants us to erase their data" };

/** What stood in the way, by the words of gateway-bff (its handlers/leaving.go). */
const HELD: Record<string, string> = {
  orders: "something still runs for them",
  topups: "a payment to their balance is on its way",
  payouts: "tokens are on their way to their wallet",
  subscription: "they still have a card subscription",
  balance: "they have more tokens than they gave up",
  others_in_team: "others work in a team that belongs to them",
  working: "one of their computers works for somebody",
};
export const inTheWay = (held: string) => HELD[held] ?? held.replace(/_/g, " ");

/** How it stands, in one sentence, and whether that is bad. */
export function standing(r: DataRequest, now = Date.now()): { says: string; bad?: boolean } {
  const ended = r.ended_at ? ` on ${dayName(r.ended_at.slice(0, 10))}` : "";
  switch (r.state) {
    case "open":
      return r.due_on < today(now) ? { says: `The answer was due on ${dayName(r.due_on)}.`, bad: true } : { says: `Answer it until ${dayName(r.due_on)}.` };
    case "set":
      if (r.held) return { says: `The account could not be deleted: ${inTheWay(r.held)}. It is tried again by itself.`, bad: true };
      return { says: `The account is deleted${r.deleted_at ? ` on ${dayName(r.deleted_at.slice(0, 10))}` : ""}. Until then they can keep it: they sign in and say so.` };
    case "erasing":
      return { says: "The account is being deleted now." };
    case "answered":
      return { says: `Answered${ended}.` };
    case "erased":
      return { says: `Erased${ended}.` };
    case "refused":
      return { says: `Refused${ended}.` };
    case "withdrawn":
      return { says: `They took it back${ended}.` };
  }
}

const STEPS: Record<string, string> = {
  came: "It came",
  file: "Made the file",
  set: "Set the account to be deleted",
  kept: "Took that back: the account stays",
  begun: "The deletion began",
  answered: "Answered",
  erased: "Everything was erased",
  refused: "Refused",
  withdrawn: "Taken back",
};
const BY_ITSELF = ["begun", "erased"];

export const stepWords = (s: Step) => `${STEPS[s.what] ?? s.what}, ${s.who ?? (BY_ITSELF.includes(s.what) ? "by itself" : "by themselves on the website")}`;

/** Whether one of us has set the account to be deleted. What a person sets on the website only they take back. */
export const setByUs = (r: DataRequest) => r.state === "set" && !!r.steps?.findLast((s) => s.what === "set")?.who;

/** "2 people wait for an answer about their data", for whoever looks at the day. */
export function waitWords(all: DataRequest[], now = Date.now()): string {
  const need = needing(all);
  if (!need.length) return "Nobody waits for an answer";
  const first = need.map((r) => r.due_on).sort()[0]!;
  return `${count(need.length, "person waits", "people wait")} for an answer, ${first < today(now) ? "due since" : "the first until"} ${dayName(first)}`;
}
