/**
 * Does anything come back through the tunnel?
 *
 * WireGuard counts every byte: the handshakes and the empty keepalive packets too. A
 * home that takes the phone's packets and passes none of them on keeps both going, so
 * neither a young handshake nor a growing counter shows that a page would load. What
 * shows it is DATA that comes back after data went out. This file reads that from two
 * readings of the counters, one second apart.
 *
 * Two readings of a phone at rest say nothing, so the app asks a small question through
 * the tunnel itself when it has not seen an answer for a while (`isAskDue`). Only
 * something that was sent and stays unanswered counts as silence.
 *
 * Pure: no React, no native code. tunnel-monitor.ts feeds it.
 */

import type { TunnelStats } from 'iogrid-tunnel-control';

// WireGuard's own timers (WireGuard paper, section 6; device/constants.go).
/** A handshake without an answer is repeated after this. */
export const REKEY_TIMEOUT_MS = 5_000;
/** Data is answered at the latest after this, if by nothing else with an empty packet. */
export const KEEPALIVE_TIMEOUT_MS = 10_000;
/** A key older than this carries nothing any more. */
export const REJECT_AFTER_TIME_S = 180;
/** Data went out and nothing came back for this long: WireGuard calls the other side silent. */
export const SILENCE_LIMIT_MS = KEEPALIVE_TIMEOUT_MS + REKEY_TIMEOUT_MS;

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
  /** When the watch began, ms. */
  since: number;
  last: TunnelStats | null;
  /** When data last came back, ms. */
  answeredAt: number | null;
  /** When the first thing went out that still has no answer, ms. */
  unansweredSince: number | null;
  /** When the app last asked its own question, ms. */
  askedAt: number | null;
}

export function beginWatch(now: number): TunnelWatch {
  return { since: now, last: null, answeredAt: null, unansweredSince: null, askedAt: null };
}

const keyExpired = (stats: TunnelStats) =>
  stats.handshakeAge < 0 || stats.handshakeAge > REJECT_AFTER_TIME_S;

/** Takes the next reading of the counters. */
export function withReading(watch: TunnelWatch, stats: TunnelStats): TunnelWatch {
  const { last } = watch;
  if (!last) return { ...watch, last: stats };

  const elapsed = stats.capturedAtUnixMs - last.capturedAtUnixMs;
  if (elapsed <= 0) return watch;
  const received = stats.received - last.received;
  const sent = stats.sent - last.sent;
  // Counters that fell belong to a new tunnel. After a longer pause more than one
  // handshake fits between the readings, so the sizes say nothing. Begin again.
  if (received < 0 || sent < 0 || elapsed > REKEY_TIMEOUT_MS) {
    return { ...beginWatch(stats.capturedAtUnixMs), last: stats };
  }

  if (carriesData(received)) {
    return { ...watch, last: stats, answeredAt: stats.capturedAtUnixMs, unansweredSince: null };
  }
  // Without a valid key nothing but handshakes goes out, and each one asks for an answer.
  const asks = carriesData(sent) || (sent > 0 && keyExpired(stats));
  return {
    ...watch,
    last: stats,
    unansweredSince: watch.unansweredSince ?? (asks ? stats.capturedAtUnixMs : null),
  };
}

/**
 * True when the app has to ask its own question to know more. Not before the first
 * reading: the answer would be hidden in it. What waits for an answer
 * is often the last packet of a finished conversation, which never gets one. So the app
 * asks early enough that two of its questions fit before the silence limit, and one lost
 * packet does not look like a lost connection.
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
  /** What went out has no answer, or the tunnel itself says nothing any more. */
  | 'silent';

export function judge(watch: TunnelWatch, now: number): TunnelVerdict {
  if (watch.unansweredSince !== null && now - watch.unansweredSince >= SILENCE_LIMIT_MS) {
    return 'silent';
  }
  // WireGuard is switched off while the phone has no network: no more readings.
  if (now - (watch.last?.capturedAtUnixMs ?? watch.since) >= SILENCE_LIMIT_MS) return 'silent';
  if (watch.answeredAt === null || !watch.last || keyExpired(watch.last)) return 'checking';
  return 'answers';
}
