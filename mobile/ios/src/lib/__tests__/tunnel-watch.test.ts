// Does anything come back through the tunnel? The rule on its own; the whole run of it,
// with a phone, a home and time that passes, is in tunnel-monitor.test.ts.

import type { TunnelStats } from 'iogrid-tunnel-control';
import {
  ANSWER_LIMIT_MS,
  beginWatch,
  carriesData,
  isAskDue,
  judge,
  KEEPALIVE_TIMEOUT_MS,
  REKEY_TIMEOUT_MS,
  SILENCE_LIMIT_MS,
  withReading,
  type TunnelWatch,
} from '@/lib/tunnel-watch';

type Reading = [at: number, counters: Partial<TunnelStats>];

const add = (watch: TunnelWatch, [at, counters]: Reading): TunnelWatch =>
  withReading(watch, { sent: 0, received: 0, ...counters } as TunnelStats, at);

const watched = (...readings: Reading[]): TunnelWatch =>
  readings.reduce(add, beginWatch(readings[0][0]));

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
    const watch = watched([0, {}], [1_000, { sent: 500, received: 900 }]);
    expect(watch.answeredAt).toBe(1_000);
    expect(watch.unansweredSince).toBeNull();
  });

  it.each([
    ['the first of two is old', 0, 60_000],
    ['the clock was set back between them', 60_000, 0],
  ])('reads no answer out of two that were not made one after the other: %s', (_, a, b) => {
    const watch = watched(
      [0, { capturedAtUnixMs: a }],
      [1_000, { sent: 500, received: 900, capturedAtUnixMs: b }],
    );
    expect(watch.answeredAt).toBeNull();
    // The next one is compared with the newer of the two again.
    const next = add(watch, [2_000, { sent: 500, received: 1_800, capturedAtUnixMs: b + 1_000 }]);
    expect(next.answeredAt).toBe(2_000);
  });

  it('does not take a keepalive or a handshake as an answer', () => {
    const watch = watched(
      [0, {}],
      [1_000, { sent: 500 }],
      [2_000, { sent: 500, received: 32 }],
      [3_000, { sent: 648, received: 32 + 92 }],
    );
    expect(watch.answeredAt).toBeNull();
    expect(watch.unansweredSince).toBe(1_000);
  });

  it('does not wait for an answer to a keepalive', () => {
    expect(watched([0, {}], [1_000, { sent: 32 }]).unansweredSince).toBeNull();
  });

  it('counts the waiting from the first packet without an answer', () => {
    const watch = watched([0, {}], [1_000, { sent: 500 }], [2_000, { sent: 1_000 }]);
    expect(watch.unansweredSince).toBe(1_000);
  });

  const before = watched([0, { received: 9_000 }], [1_000, { received: 9_900 }]);

  it('begins again with the counters of a new tunnel', () => {
    const after = add(before, [2_000, { received: 92 }]);
    expect(after.answeredAt).toBeNull();
    expect(judge(after, 2_000)).toBe('checking');
  });

  it('begins again after a pause in which the sizes say nothing', () => {
    const after = add(before, [1_001 + REKEY_TIMEOUT_MS, { received: 15_000 }]);
    expect(after.answeredAt).toBeNull();
  });

  it('does not begin the silence again with a new tunnel', () => {
    let watch = before;
    for (let at = 2_000; at < 1_000 + ANSWER_LIMIT_MS; at += 1_000) {
      watch = add(watch, [at, { sent: 148, received: at % 2_000 ? 92 : 0 }]);
    }
    expect(judge(watch, 999 + ANSWER_LIMIT_MS)).toBe('checking');
    expect(judge(watch, 1_000 + ANSWER_LIMIT_MS)).toBe('silent');
  });
});

describe('isAskDue', () => {
  const answered = watched([0, {}], [1_000, { received: 900 }]);

  it('asks as soon as an answer can be seen: after the first reading', () => {
    expect(isAskDue(beginWatch(0), 1_000)).toBe(false);
    expect(isAskDue(watched([1_000, {}]), 1_000)).toBe(true);
  });

  it('leaves a quiet tunnel alone for as long as WireGuard does', () => {
    expect(isAskDue(answered, 999 + KEEPALIVE_TIMEOUT_MS)).toBe(false);
    expect(isAskDue(answered, 1_000 + KEEPALIVE_TIMEOUT_MS)).toBe(true);
  });

  it('asks sooner when something waits for an answer', () => {
    const waiting = add(answered, [2_000, { sent: 96, received: 900 }]);
    expect(isAskDue(waiting, 999 + REKEY_TIMEOUT_MS)).toBe(false);
    expect(isAskDue(waiting, 1_000 + REKEY_TIMEOUT_MS)).toBe(true);
  });

  it('repeats a question as WireGuard repeats a handshake', () => {
    const asked = { ...watched([0, {}]), askedAt: 0 };
    expect(isAskDue(asked, REKEY_TIMEOUT_MS - 1)).toBe(false);
    expect(isAskDue(asked, REKEY_TIMEOUT_MS)).toBe(true);
  });
});

describe('judge', () => {
  it("draws the line where WireGuard's own timers do: 15 seconds without an answer", () => {
    expect(SILENCE_LIMIT_MS).toBe(15_000);
    const waiting = watched(
      [0, {}],
      [1_000, { sent: 500, received: 900 }],
      ...Array.from({ length: 16 }, (_, i): Reading => [
        2_000 + i * 1_000,
        { sent: 1_000 + i * 500, received: 900 },
      ]),
    );
    expect(judge(waiting, 1_999 + SILENCE_LIMIT_MS)).toBe('answers');
    expect(judge(waiting, 2_000 + SILENCE_LIMIT_MS)).toBe('silent');
  });

  it('says nothing about a tunnel that has shown no answer yet', () => {
    // A finished handshake and received bytes are not enough.
    expect(judge(watched([0, { handshakeAge: 0, received: 92 }]), 1_000)).toBe('checking');
  });

  it('believes no answer for longer than 25 seconds, whatever became of the question', () => {
    expect(ANSWER_LIMIT_MS).toBe(25_000);
    const quiet = Array.from({ length: 25 }, (_, i): Reading => [
      (i + 1) * 1_000,
      { received: 900 },
    ]);
    const answered = watched([0, {}], ...quiet);
    expect(judge(answered, 999 + ANSWER_LIMIT_MS)).toBe('answers');
    expect(judge(answered, 1_000 + ANSWER_LIMIT_MS)).toBe('silent');
  });

  it('calls a tunnel silent that gives no more readings', () => {
    const watch = watched([0, {}], [1_000, { received: 900 }]);
    expect(judge(watch, 999 + SILENCE_LIMIT_MS)).toBe('answers');
    expect(judge(watch, 1_000 + SILENCE_LIMIT_MS)).toBe('silent');
    expect(judge(beginWatch(0), SILENCE_LIMIT_MS)).toBe('silent');
  });
});
