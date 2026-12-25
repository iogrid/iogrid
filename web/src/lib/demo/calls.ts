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
/** No demo lasts longer, with all the waiting before it: how long it may last is a setting of the service. */
const KEPT_FOR = 3 * 60 * 60_000;

/** What this tab knows. It is gone with the tab, and other tabs do not see it; but see `remember`. */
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
}

function read(from: () => Storage): Memory & { at?: number } {
  try {
    const m: unknown = JSON.parse(from().getItem(PLACE) ?? "{}");
    return isObject(m) ? m : {};
  } catch {
    return {};
  }
}

export const recall = (): Memory => read(() => sessionStorage);

/** A phone or a tablet: a finger is what it is used with. */
export const isPhone = () => window.matchMedia?.("(pointer: coarse)").matches ?? false;

/**
 * A phone that needs its memory ends the whole browser while another app is in front, and then
 * the tab comes back without what it knew. So on a phone the demo is kept outside of the tab
 * too, until it is over. Not on a computer: that one can belong to several people.
 */
export function remember(m: Memory): void {
  const { id } = recall();
  try {
    sessionStorage.setItem(PLACE, JSON.stringify(m));
    if (m.id && isPhone()) localStorage.setItem(PLACE, JSON.stringify({ ...m, at: Date.now() }));
    else if (id && id === read(() => localStorage).id) localStorage.removeItem(PLACE);
  } catch {
    // The browser keeps nothing for this page. Then a reload needs the link again.
  }
}

/** Outside of the tab only where this demo is kept already: another tab can have a newer one. */
export function keepStart(start: Progress): void {
  const m = { ...recall(), start };
  try {
    sessionStorage.setItem(PLACE, JSON.stringify(m));
    const kept = read(() => localStorage);
    if (m.id && m.id === kept.id) localStorage.setItem(PLACE, JSON.stringify({ ...kept, start }));
  } catch {
    // Then a page that is loaded again begins with the step that is on.
  }
}

/** The demo of a tab that is gone, if it can still run and was not started with another link. */
export function lostOne(reference?: string): Memory | undefined {
  const { at = 0, ...m } = read(() => localStorage);
  if (!m.id || !m.key || (reference && reference !== m.reference)) return undefined;
  if (Date.now() - at < KEPT_FOR) return m;
  localStorage.removeItem(PLACE);
  return undefined;
}

/**
 * Takes the reference out of the address: whoever sees the address bar could use up the link.
 * The browser's own history keeps the address of the first load all the same, and no page can
 * change that. It returns undefined if there is none, and "" for one that cannot be right.
 */
export function takeReference(): string | undefined {
  const { hash } = window.location;
  if (!hash) return undefined;
  window.history.replaceState(window.history.state, "", window.location.pathname);
  return referenceIn(hash) ?? "";
}
