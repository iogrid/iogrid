/**
 * Does anything come back through the tunnel?
 *
 * WireGuard counts every byte: the handshakes and the empty keepalive packets too. A
 * home that takes the phone's packets and passes none of them on keeps both going, so
 * neither a young handshake nor a growing counter shows that a page would load. What
 * shows it is DATA that comes back. This file reads that from two readings of the
 * counters, one second apart. The age of the handshake is not asked for: data comes back
 * only under a valid key, and the extension measures that age by the time of day.
 *
 * Two readings of a phone at rest say nothing, so the app asks a small question through
 * the tunnel itself when it has not seen an answer for a while (`isAskDue`). That
 * question may never reach the counters, so no answer lasts longer than ANSWER_LIMIT_MS.
 *
 * Pure: no React, no native code. tunnel-monitor.ts feeds it. Every `now` is a reading of
 * the app's own clock that only runs forward (performance.now), never the time of day,
 * which a person can set.
 */

import type { TunnelStats } from 'iogrid-tunnel-control';

// WireGuard's own timers (WireGuard paper, section 6; device/constants.go).
/** A handshake without an answer is repeated after this. */
export const REKEY_TIMEOUT_MS = 5_000;
/** Data is answered at the latest after this, if by nothing else with an empty packet. */
export const KEEPALIVE_TIMEOUT_MS = 10_000;
/** Data went out and nothing came back for this long: WireGuard calls the other side silent. */
export const SILENCE_LIMIT_MS = KEEPALIVE_TIMEOUT_MS + REKEY_TIMEOUT_MS;
/**
 * No answer lasts longer than this. After KEEPALIVE_TIMEOUT_MS of quiet the app asks, and
 * then its question has the same time as any other packet. So a quiet phone learns of a
 * dead tunnel after 25 seconds at most, a busy one after 15.
 */
export const ANSWER_LIMIT_MS = KEEPALIVE_TIMEOUT_MS + SILENCE_LIMIT_MS;

// Sizes of WireGuard's own messages. A data packet has at least 20 bytes inside.
const EMPTY_PACKET = 32;
const HANDSHAKES = [0, 92, 148, 92 + 148]; // response, initiation

/**
 * True when so many bytes between two readings cannot be WireGuard's own traffic alone:
 * one handshake message of each kind and two empty packets. A data packet that happens
 * to have one of those sizes is missed; the next one is not.
 */
export function carriesData(bytes: number): boolean {
  return !HANDSHAKES.some((handshake) =>
    [0, 1, 2].some((empty) => bytes === handshake + empty * EMPTY_PACKET),
  );
}

export interface TunnelWatch {
  /** The last answer from before this watch, or its beginning: silence counts from here. */
  since: number;
  last: TunnelStats | null;
  /** When `last` arrived. */
  lastAt: number | null;
  /** When data last came back. */
  answeredAt: number | null;
  /** When the first data went out that still has no answer. */
  unansweredSince: number | null;
  /** When the app last asked its own question. */
  askedAt: number | null;
}

export function beginWatch(now: number): TunnelWatch {
  return {
    since: now,
    last: null,
    lastAt: null,
    answeredAt: null,
    unansweredSince: null,
    askedAt: null,
  };
}

/** Takes the next reading of the counters. */
export function withReading(watch: TunnelWatch, stats: TunnelStats, now: number): TunnelWatch {
  const next: TunnelWatch = { ...watch, last: stats, lastAt: now };
  if (watch.last === null || watch.lastAt === null) return next;

  const received = stats.received - watch.last.received;
  const sent = stats.sent - watch.last.sent;
  // Counters that fell belong to a new tunnel. After a longer pause more than one
  // handshake fits between the readings, so the sizes say nothing. Begin again, but let
  // the silence go on: a tunnel that begins again and again never answers either.
  if (received < 0 || sent < 0 || now - watch.lastAt > REKEY_TIMEOUT_MS) {
    return { ...beginWatch(watch.answeredAt ?? watch.since), last: stats, lastAt: now };
  }

  // The same when one of the two was made long before it arrived, as the one that was asked
  // for just before iOS stopped the app: more lies between them than their arrival says.
  // The time of day may jump between two readings; that costs one of them.
  if (Math.abs(stats.capturedAtUnixMs - watch.last.capturedAtUnixMs) > REKEY_TIMEOUT_MS) return next;

  if (carriesData(received)) return { ...next, answeredAt: now, unansweredSince: null };
  if (carriesData(sent)) next.unansweredSince ??= now;
  return next;
}

/**
 * True when the app has to ask its own question to know more. Not before the first
 * reading: the answer would be hidden in it. What waits for an answer is often the last
 * packet of a finished conversation, which never gets one. So the app asks early enough
 * that two of its questions fit before the silence limit, and one lost packet does not
 * look like a lost connection.
 */
export function isAskDue(watch: TunnelWatch, now: number): boolean {
  if (!watch.last) return false;
  const patience = watch.unansweredSince === null ? KEEPALIVE_TIMEOUT_MS : REKEY_TIMEOUT_MS;
  if (watch.answeredAt !== null && now - watch.answeredAt < patience) return false;
  return watch.askedAt === null || now - watch.askedAt >= REKEY_TIMEOUT_MS;
}

export type TunnelVerdict =
  /** Data came back, and nothing has waited too long for an answer since. */
  | 'answers'
  /** Too early to say. */
  | 'checking'
  /** Nothing has come back for too long, or the tunnel itself says nothing any more. */
  | 'silent';

export function judge(watch: TunnelWatch, now: number): TunnelVerdict {
  if (watch.unansweredSince !== null && now - watch.unansweredSince >= SILENCE_LIMIT_MS) {
    return 'silent';
  }
  // Whatever became of the app's own question.
  if (now - (watch.answeredAt ?? watch.since) >= ANSWER_LIMIT_MS) return 'silent';
  // WireGuard is switched off while the phone has no network: no more readings.
  if (now - (watch.lastAt ?? watch.since) >= SILENCE_LIMIT_MS) return 'silent';
  return watch.answeredAt === null ? 'checking' : 'answers';
}
