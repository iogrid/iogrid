import { call, isObject, referenceIn } from "@/lib/visitor-call";

import type { Progress } from "./progress";
import { isDemoState, type DemoState } from "./protocol";

/** The calls of a visitor (docs/how-to/show-an-app-in-the-browser.md). */

export interface Started extends DemoState {
  id: string;
  viewer_key: string;
}

/** Starts a demo for the reference of a link. */
export const startDemo = (base: string, reference: string) =>
  call<Started>(
    `${base}/v1/demos`,
    { body: { reference } },
    (v) => isDemoState(v) && typeof v.id === "string" && typeof v.viewer_key === "string",
  );

/** Asks where a demo stands, for when the socket does not say it. */
export const demoState = (base: string, id: string, key: string) =>
  call<DemoState>(`${base}/v1/demos/${encodeURIComponent(id)}/state`, { key }, isDemoState);

export const socketUrl = (base: string, id: string) =>
  `${base.replace(/^http/, "ws")}/v1/demos/${encodeURIComponent(id)}/view`;

const PLACE = "iogrid-demo";

/** What this tab knows. It is gone with the tab, and other tabs do not see it; but see `keep`. */
export interface Memory {
  reference?: string;
  /** Everything goes through the relay, also in the next demo. */
  apart?: true;
  /** The demo that this tab has started. */
  id?: string;
  key?: string;
  /** On a computer: the name of the window that has the phone (own-window.ts). */
  own?: string;
  /** For that window, once: the click that opened it was the start. */
  begins?: true;
  /** How far its start was when the last step began, so that a page that is loaded again does not begin at zero. */
  start?: Progress;
  /** He has pressed "End", and nobody has said yet that it is over. Whatever page finds this demo again goes on with that. */
  ending?: true;
}

export function recall(): Memory {
  try {
    const m: unknown = JSON.parse(sessionStorage.getItem(PLACE) ?? "{}");
    return isObject(m) ? m : {};
  } catch {
    return {};
  }
}

export function remember(m: Memory): void {
  try {
    sessionStorage.setItem(PLACE, JSON.stringify(m));
  } catch {
    // The browser keeps nothing for this page. Then a reload needs the link again.
  }
}

/** A phone or a tablet: a finger is what it is used with. */
export const isPhone = () => window.matchMedia?.("(pointer: coarse)").matches ?? false;

/**
 * The demos of this browser that nobody has ended yet, the newest last. A phone goes on without its
 * page, for as long as its maker lets it: so there is no hour after which one is forgotten here.
 */
function kept(): Memory[] {
  try {
    return [JSON.parse(localStorage.getItem(PLACE) ?? "[]") as unknown].flat().filter(isObject);
  } catch {
    return [];
  }
}

function save(all: Memory[]): void {
  try {
    if (all.length) localStorage.setItem(PLACE, JSON.stringify(all));
    else localStorage.removeItem(PLACE);
  } catch {
    // Then only this tab knows its demo.
  }
}

/** So that he finds his phone again when this tab is gone: he closed it, or a phone that needed its memory did. */
export const keep = (m: Memory) => save([...kept().filter((k) => k.reference !== m.reference), m]);

/** The service has said that this one is over. */
export const drop = (id: string) => save(kept().filter((k) => k.id !== id));

/** Outside of the tab only where this demo is kept already: another tab can have a newer one. */
export function keepAlso(more: Pick<Memory, "start" | "ending">): void {
  const { id } = recall();
  remember({ ...recall(), ...more });
  save(kept().map((k) => (k.id === id ? { ...k, ...more } : k)));
}

/**
 * The demo that this browser has started with this link. Without a link the newest one, but only on
 * a phone: a computer can belong to several people.
 */
export function lostOne(reference?: string): Memory | undefined {
  const all = kept().filter((k) => k.id && k.key);
  return reference ? all.find((k) => k.reference === reference) : isPhone() ? all.at(-1) : undefined;
}

/**
 * What this tab knows and, when that is no demo, the one that this browser has: another tab can have
 * started it a moment ago. Two starts with one link are never two phones.
 */
export function find(): Memory {
  const m = recall();
  const lost = m.id ? undefined : lostOne(m.reference);
  if (!lost) return m;
  const found = { ...lost, apart: m.apart ?? lost.apart };
  remember(found);
  return found;
}

/**
 * Takes the reference out of the address: whoever sees the address bar could use up the link.
 * The browser's own history keeps the address of the first load all the same, and no page can
 * change that. It returns undefined if there is none, and "" for one that cannot be right.
 */
export function takeReference(): string | undefined {
  const { hash } = window.location;
  if (!hash) return undefined;
  // The framework keeps the address in its state too. In JSON a backslash is written twice.
  const state = JSON.stringify(window.history.state).split(JSON.stringify(hash).slice(1, -1)).join("");
  window.history.replaceState(JSON.parse(state), "", window.location.pathname);
  return referenceIn(hash) ?? "";
}
