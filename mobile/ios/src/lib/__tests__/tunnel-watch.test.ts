// Does anything come back through the tunnel? The rule on its own; the whole run of it,
// with a phone, a home and time that passes, is in tunnel-monitor.test.ts.

import type { TunnelStats } from 'iogrid-tunnel-control';
import {
  beginWatch,
  carriesData,
  isAskDue,
  judge,
  KEEPALIVE_TIMEOUT_MS,
  REJECT_AFTER_TIME_S,
  REKEY_TIMEOUT_MS,
  SILENCE_LIMIT_MS,
  withReading,
  type TunnelWatch,
} from '@/lib/tunnel-watch';

const reading = (at: number, over: Partial<TunnelStats> = {}): TunnelStats => ({
  sessionId: 'session',
  sent: 0,
  received: 0,
  latency: -1,
  handshakeAge: 30,
  capturedAtUnixMs: at,
  ...over,
});

const watched = (...readings: TunnelStats[]): TunnelWatch =>
  readings.reduce(withReading, beginWatch(readings[0].capturedAtUnixMs));

describe('carriesData', () => {
  it('knows the messages WireGuard sends for itself', () => {
    const keepalive = 32;
    const initiation = 148;
    const response = 92;
    for (const own of [
      0,
      keepalive,
      2 * keepalive,
      response,
      response + keepalive,
      initiation,
      initiation + keepalive,
      initiation + response,
    ]) {
      expect([own, carriesData(own)]).toEqual([own, false]);
    }
  });

  it('knows data, down to the smallest packets of a real conversation', () => {
    // Inside plus WireGuard's 32 bytes; the phone fills up to 16, the home does not.
    const question = 64 + 32; // a DNS question from the phone
    const answer = 72 + 32; // its answer from the home
    const ack = 40 + 32;
    for (const data of [question, answer, ack, answer + 32, answer + 92, 1452, 1_000_000]) {
      expect([data, carriesData(data)]).toEqual([data, true]);
    }
  });
});

describe('withReading', () => {
  it('takes data that comes back as an answer', () => {
    const watch = watched(reading(0), reading(1_000, { sent: 500, received: 900 }));
    expect(watch.answeredAt).toBe(1_000);
    expect(watch.unansweredSince).toBeNull();
  });

  it('does not take a keepalive or a handshake as an answer', () => {
    const watch = watched(
      reading(0),
      reading(1_000, { sent: 500 }),
      reading(2_000, { sent: 500, received: 32 }),
      reading(3_000, { sent: 648, received: 32 + 92, handshakeAge: 0 }),
    );
    expect(watch.answeredAt).toBeNull();
    expect(watch.unansweredSince).toBe(1_000);
  });

  it('does not wait for an answer to a keepalive', () => {
    expect(watched(reading(0), reading(1_000, { sent: 32 })).unansweredSince).toBeNull();
  });

  it('waits for an answer to a handshake once the key has expired', () => {
    const old = { handshakeAge: REJECT_AFTER_TIME_S + 1 };
    const watch = watched(reading(0, old), reading(1_000, { ...old, sent: 148 }));
    expect(watch.unansweredSince).toBe(1_000);
  });

  it('begins again with the counters of a new tunnel', () => {
    const before = watched(reading(0, { received: 9_000 }), reading(1_000, { received: 9_900 }));
    const after = withReading(before, reading(2_000, { received: 92, handshakeAge: 0 }));
    expect(after.answeredAt).toBeNull();
    expect(judge(after, 2_000)).toBe('checking');
  });

  it('begins again after a pause in which the sizes say nothing', () => {
    const before = watched(reading(0), reading(1_000, { received: 900 }));
    const after = withReading(before, reading(1_001 + REKEY_TIMEOUT_MS, { received: 5_000 }));
    expect(after.answeredAt).toBeNull();
  });
});

describe('isAskDue', () => {
  const answered = watched(reading(0), reading(1_000, { received: 900 }));

  it('asks as soon as an answer can be seen: after the first reading', () => {
    expect(isAskDue(beginWatch(0), 1_000)).toBe(false);
    expect(isAskDue(watched(reading(1_000)), 1_000)).toBe(true);
  });

  it('leaves a quiet tunnel alone for as long as WireGuard does', () => {
    expect(isAskDue(answered, 999 + KEEPALIVE_TIMEOUT_MS)).toBe(false);
    expect(isAskDue(answered, 1_000 + KEEPALIVE_TIMEOUT_MS)).toBe(true);
  });

  it('asks sooner when something waits for an answer', () => {
    const waiting = withReading(answered, reading(2_000, { sent: 96, received: 900 }));
    expect(isAskDue(waiting, 999 + REKEY_TIMEOUT_MS)).toBe(false);
    expect(isAskDue(waiting, 1_000 + REKEY_TIMEOUT_MS)).toBe(true);
  });

  it('repeats a question as WireGuard repeats a handshake', () => {
    const asked = { ...watched(reading(0)), askedAt: 0 };
    expect(isAskDue(asked, REKEY_TIMEOUT_MS - 1)).toBe(false);
    expect(isAskDue(asked, REKEY_TIMEOUT_MS)).toBe(true);
  });
});

describe('judge', () => {
  it("draws the line where WireGuard's own timers do: 15 seconds without an answer", () => {
    expect(SILENCE_LIMIT_MS).toBe(15_000);
    const waiting = watched(
      reading(0),
      reading(1_000, { sent: 500, received: 900 }),
      reading(2_000, { sent: 1_000, received: 900 }),
      ...Array.from({ length: 15 }, (_, i) =>
        reading(3_000 + i * 1_000, { sent: 1_500 + i * 500, received: 900 }),
      ),
    );
    expect(judge(waiting, 2_000 + SILENCE_LIMIT_MS - 1)).toBe('answers');
    expect(judge(waiting, 2_000 + SILENCE_LIMIT_MS)).toBe('silent');
  });

  it('says nothing about a tunnel that has shown no answer yet', () => {
    // A finished handshake and received bytes are not enough.
    const watch = watched(reading(0, { handshakeAge: 0, received: 92 }));
    expect(judge(watch, 1_000)).toBe('checking');
  });

  it('does not call a tunnel with an expired key connected', () => {
    const watch = watched(
      reading(0),
      reading(1_000, { received: 900 }),
      reading(2_000, { received: 900, handshakeAge: REJECT_AFTER_TIME_S + 1 }),
    );
    expect(judge(watch, 2_000)).toBe('checking');
  });

  it('calls a tunnel silent that gives no more readings', () => {
    const watch = watched(reading(0), reading(1_000, { received: 900 }));
    expect(judge(watch, 999 + SILENCE_LIMIT_MS)).toBe('answers');
    expect(judge(watch, 1_000 + SILENCE_LIMIT_MS)).toBe('silent');
    expect(judge(beginWatch(0), SILENCE_LIMIT_MS)).toBe('silent');
  });
});
