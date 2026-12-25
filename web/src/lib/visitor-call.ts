/**
 * What a page needs that is opened with a link, by somebody who has no account with us: a
 * demo in the browser (ADR 0006), and an app for an iPhone (ADR 0005).
 */

/**
 * The secret behind the # of a link: 32 random bytes, base64url. What a messenger or a sentence
 * has put behind it, such as a full stop, a bracket or a counter, does not belong to it. One more
 * letter does: then it is not known which part is wrong.
 */
const REFERENCE = /^#([A-Za-z0-9_-]{43})(?![A-Za-z0-9_-])/;

/** The reference in the part of an address from the # on, undefined if there is no whole one. */
export const referenceIn = (hash: string): string | undefined => REFERENCE.exec(hash)?.[1];

/**
 * `refused` is the word of the server, or one of ours: `offline`, `failed`. `pause` is how
 * many seconds the server wants us to wait before the next try, if it says so.
 */
export type Answer<T> = { ok: true; value: T } | { ok: false; refused: string; pause?: number };

export const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null;

/** Asks build-gateway, which is on another host: without a cookie and without a referrer. */
export async function call<T>(
  url: string,
  init: { body?: unknown; key?: string; seconds?: number },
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
      signal: AbortSignal.timeout((init.seconds ?? 30) * 1000),
    });
    const value: unknown = await answer.json().catch(() => null);
    if (answer.ok) return isObject(value) && isRight(value) ? { ok: true, value: value as T } : { ok: false, refused: "failed" };
    const pause = Number(answer.headers.get("Retry-After"));
    return {
      ok: false,
      refused: isObject(value) && typeof value.error === "string" ? value.error : "failed",
      ...(pause > 0 && { pause }),
    };
  } catch {
    return { ok: false, refused: "offline" };
  }
}
