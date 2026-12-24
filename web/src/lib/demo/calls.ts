import { isDemoState, type DemoState } from "./protocol";

/** The calls of a visitor (docs/how-to/show-an-app-in-the-browser.md). */

export interface Started extends DemoState {
  id: string;
  viewer_key: string;
}

/** `refused` is the word of the server, or one of ours: `offline`, `failed`. */
export type Answer<T> = { ok: true; value: T } | { ok: false; refused: string };

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null;

async function call<T>(
  url: string,
  init: { body?: unknown; key?: string },
  isRight: (v: Record<string, unknown>) => boolean,
): Promise<Answer<T>> {
  try {
    const answer = await fetch(url, {
      method: "POST",
      headers: {
        ...(init.body !== undefined && { "Content-Type": "application/json" }),
        ...(init.key !== undefined && { Authorization: `Bearer ${init.key}` }),
      },
      body: init.body === undefined ? undefined : JSON.stringify(init.body),
      cache: "no-store",
      credentials: "omit",
      referrerPolicy: "no-referrer",
      signal: AbortSignal.timeout(30_000),
    });
    const value: unknown = await answer.json().catch(() => null);
    if (answer.ok) return isObject(value) && isRight(value) ? { ok: true, value: value as T } : { ok: false, refused: "failed" };
    return { ok: false, refused: isObject(value) && typeof value.error === "string" ? value.error : "failed" };
  } catch {
    return { ok: false, refused: "offline" };
  }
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
/** No demo lasts longer, with all the waiting before it. */
const KEPT_FOR = 60 * 60_000;
const REFERENCE = /^[A-Za-z0-9_-]{43}$/;

/** What this tab knows. It is gone with the tab, and other tabs do not see it; but see `remember`. */
export interface Memory {
  reference?: string;
  /** The demo that this tab has started. */
  id?: string;
  key?: string;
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
  const part = window.location.hash.slice(1);
  if (!part) return undefined;
  window.history.replaceState(window.history.state, "", window.location.pathname);
  return REFERENCE.test(part) ? part : "";
}
