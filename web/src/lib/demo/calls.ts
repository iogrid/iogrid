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
const REFERENCE = /^[A-Za-z0-9_-]{43}$/;

/** What this tab knows. It is gone with the tab, and other tabs do not see it. */
export interface Memory {
  reference?: string;
  /** The demo that this tab has started. */
  id?: string;
  key?: string;
}

export function recall(): Memory {
  try {
    const m: unknown = JSON.parse(sessionStorage.getItem(PLACE) ?? "{}");
    return isObject(m) ? (m as Memory) : {};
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
