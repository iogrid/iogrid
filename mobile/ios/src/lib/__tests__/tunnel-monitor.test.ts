// What a person sees about the VPN, second by second: a phone, a home and time that
// passes, with WireGuard's real message sizes and timers. The native module is played by
// PlayedVpn below; everything that decides is the app's own code.

import type { TunnelStats, TunnelStatus } from 'iogrid-tunnel-control';
import type { TunnelState } from '@/lib/connection-gate';
import { TunnelMonitor, type TunnelProblem, type TunnelView } from '@/lib/tunnel-monitor';

/**
 * How the home behaves.
 *  - passes: packets go to the internet and answers come back.
 *  - drops:  it takes the packets and answers WireGuard, but passes nothing on.
 *  - gone:   nothing comes back at all.
 */
type Home = 'passes' | 'drops' | 'gone';

class PlayedVpn {
  status: TunnelStatus = 'disconnected';
  home: Home = 'passes';
  /** Without a network WireGuard is off and gives no readings. */
  network = true;
  /** Bytes the phone's other apps send in each second. */
  traffic = 0;
  /** The phone has sent a last packet that needs no answer, after each answer. */
  lastWord = false;
  loseQuestions = 0;
  questions = 0;
  stops = 0;
  stopFails = false;
  stopHasNoEffect = false;

  private sent = 0;
  private received = 0;
  private handshakeAt = 0;
  private triedAt = 0;
  private keepaliveAt = 0;
  private waiting: string[] = [];
  private statusListeners = new Set<(e: { status: TunnelStatus }) => void>();
  private statsListeners = new Set<(s: TunnelStats) => void>();

  up() {
    this.sent = 148;
    this.received = 92;
    this.handshakeAt = Date.now();
    this.report('connected');
  }

  report(status: TunnelStatus) {
    this.status = status;
    for (const listener of this.statusListeners) listener({ status });
  }

  /** One second of WireGuard, then the reading the app gets. */
  second() {
    const now = Date.now();
    if (this.status !== 'connected' || !this.network) {
      this.waiting = [];
      return;
    }
    const age = (now - this.handshakeAt) / 1000;
    if (age >= 120 && now - this.triedAt >= 5_000) {
      this.triedAt = now;
      this.sent += 148;
      if (this.home !== 'gone') {
        this.received += 92;
        this.handshakeAt = now;
      }
    }
    const packets = this.waiting;
    this.waiting = [];
    if (this.traffic) packets.push('traffic');
    if (now - this.handshakeAt <= 180_000) {
      for (const packet of packets) {
        this.sent += packet === 'traffic' ? this.traffic : 96;
        if (packet === 'last word') continue;
        if (this.home === 'passes') {
          this.received += packet === 'traffic' ? 4 * this.traffic : 104;
          if (this.lastWord) this.waiting.push('last word');
        } else if (this.home === 'drops' && now - this.keepaliveAt >= 10_000) {
          this.keepaliveAt = now;
          this.received += 32;
        }
      }
    }
    const stats: TunnelStats = {
      sessionId: 'session',
      sent: this.sent,
      received: this.received,
      latency: -1,
      handshakeAge: Math.floor((now - this.handshakeAt) / 1000),
      capturedAtUnixMs: now,
    };
    for (const listener of this.statsListeners) listener(stats);
  }

  networkBack() {
    this.network = true;
    this.sent = 148;
    this.received = 92;
    this.handshakeAt = Date.now();
  }

  control = {
    getStatus: async () => this.status,
    onStatusChange: (listener: (e: { status: TunnelStatus }) => void) => {
      this.statusListeners.add(listener);
      return { remove: () => this.statusListeners.delete(listener) } as never;
    },
    onStatsUpdate: (listener: (s: TunnelStats) => void) => {
      this.statsListeners.add(listener);
      return { remove: () => this.statsListeners.delete(listener) } as never;
    },
    stopTunnel: async () => {
      this.stops += 1;
      if (this.stopFails) throw new Error('LOAD_FAILED');
      if (this.stopHasNoEffect) return;
      this.report('disconnecting');
      this.report('disconnected');
    },
    ask: () => {
      this.questions += 1;
      if (this.loseQuestions > 0) this.loseQuestions -= 1;
      else this.waiting.push('question');
    },
  };
}

let vpn: PlayedVpn;
let monitor: TunnelMonitor;
let views: TunnelView[];
let problems: TunnelProblem[];
let end: () => void;

const state = (): TunnelState => views[views.length - 1]?.state ?? 'OFF';
const received = () => views[views.length - 1].receivedBytes;
/** Every state on the screen from the view number `from` on, without repeats in a row. */
const statesSince = (from: number) =>
  views
    .slice(from)
    .map((v) => v.state)
    .filter((s, i, all) => i === 0 || s !== all[i - 1]);

/** Lets seconds pass and returns the states that were on the screen. */
async function seconds(n: number): Promise<TunnelState[]> {
  const before = views.length;
  const first = state();
  for (let i = 0; i < n; i += 1) {
    await jest.advanceTimersByTimeAsync(1_000);
    vpn.second();
  }
  return [first, ...statesSince(before)].filter((s, i, all) => i === 0 || s !== all[i - 1]);
}

function openApp() {
  views = [];
  problems = [];
  monitor = new TunnelMonitor({
    control: vpn.control,
    onView: (view) => views.push(view),
    onProblem: (problem) => problems.push(problem),
  });
  end = monitor.start();
}

async function connected() {
  openApp();
  vpn.up();
  await seconds(3);
  expect(state()).toBe('CONNECTED');
}

beforeEach(() => {
  jest.useFakeTimers({ now: new Date('2026-01-01T12:00:00Z') });
  vpn = new PlayedVpn();
});

afterEach(() => {
  end();
  jest.useRealTimers();
});

describe('while answers come back', () => {
  it('says Connected after the first answer, not after the handshake', async () => {
    openApp();
    vpn.up();
    expect(state()).toBe('VERIFYING');
    await seconds(3);
    expect(state()).toBe('CONNECTED');
  });

  it('stays Connected for an hour on a phone that sends nothing', async () => {
    await connected();
    expect(await seconds(3_600)).toEqual(['CONNECTED']);
  });

  it('stays Connected when the last packet of each conversation has no answer', async () => {
    vpn.lastWord = true;
    await connected();
    expect(await seconds(600)).toEqual(['CONNECTED']);
  });

  it('stays Connected when one question gets lost', async () => {
    vpn.lastWord = true;
    await connected();
    vpn.loseQuestions = 1;
    expect(await seconds(60)).toEqual(['CONNECTED']);
  });

  it('asks nothing while the phone has answers of its own', async () => {
    await connected();
    vpn.traffic = 1_000;
    await seconds(2);
    const { questions } = vpn;
    await seconds(120);
    expect(vpn.questions).toBe(questions);
  });

  it('shows the bytes of both directions', async () => {
    await connected();
    vpn.traffic = 1_000;
    await seconds(1);
    const before = views[views.length - 1];
    await seconds(1);
    const after = views[views.length - 1];
    expect(after.sentBytes - before.sentBytes).toBe(1_000);
    expect(after.receivedBytes - before.receivedBytes).toBe(4_000);
  });
});

describe('when nothing gets through any more', () => {
  it('says so 15 seconds after the first packet without an answer', async () => {
    vpn.traffic = 1_000;
    await connected();
    vpn.home = 'gone';
    expect(await seconds(15)).toEqual(['CONNECTED']);
    expect(await seconds(1)).toEqual(['CONNECTED', 'NO_CONNECTION']);
  });

  it('says so although the home goes on answering WireGuard', async () => {
    vpn.traffic = 1_000;
    await connected();
    vpn.home = 'drops';
    const before = received();
    await seconds(16);
    expect(state()).toBe('NO_CONNECTION');
    expect(await seconds(600)).toEqual(['NO_CONNECTION']);
    // The keepalives and handshakes that a look at received bytes would take for life.
    expect(received()).toBeGreaterThan(before);
  });

  it('finds out on a phone that sends nothing itself', async () => {
    await connected();
    vpn.home = 'drops';
    await seconds(30);
    expect(state()).toBe('NO_CONNECTION');
  });

  it('keeps saying it while the home is gone, and keeps trying', async () => {
    await connected();
    vpn.home = 'gone';
    await seconds(30);
    const { questions } = vpn;
    expect(await seconds(900)).toEqual(['NO_CONNECTION']);
    expect(vpn.questions).toBeGreaterThan(questions + 100);
    expect(vpn.stops).toBe(0);
    expect(problems).toEqual([]);
  });

  it.each<Home>(['gone', 'drops'])('says Connected again by itself (%s)', async (home) => {
    await connected();
    vpn.home = home;
    await seconds(400);
    expect(state()).toBe('NO_CONNECTION');
    vpn.home = 'passes';
    expect(await seconds(12)).toEqual(['NO_CONNECTION', 'CONNECTED']);
  });

  it('says it without a network too, and comes back with it', async () => {
    await connected();
    vpn.network = false;
    await seconds(16);
    expect(state()).toBe('NO_CONNECTION');
    vpn.networkBack();
    await seconds(8);
    expect(state()).toBe('CONNECTED');
  });

  it('never says Connected about a home that has passed nothing on', async () => {
    vpn.home = 'drops';
    openApp();
    vpn.up();
    await seconds(120);
    expect(statesSince(0)).toEqual(['VERIFYING', 'NO_CONNECTION']);
  });
});

describe('an app that was away', () => {
  it('finds the tunnel that is up already', async () => {
    vpn.up();
    openApp();
    await seconds(4);
    expect(statesSince(0)).toEqual(['VERIFYING', 'CONNECTED']);
  });

  it('believes neither old answers nor old silence after ten minutes off the screen', async () => {
    await connected();
    vpn.home = 'drops';
    jest.setSystemTime(Date.now() + 600_000);
    expect(await seconds(10)).toEqual(['CONNECTED', 'VERIFYING']);
    vpn.home = 'passes';
    await seconds(10);
    expect(state()).toBe('CONNECTED');

    vpn.home = 'gone';
    await seconds(30);
    expect(state()).toBe('NO_CONNECTION');
    vpn.home = 'passes';
    jest.setSystemTime(Date.now() + 600_000);
    expect(await seconds(10)).toEqual(['NO_CONNECTION', 'VERIFYING', 'CONNECTED']);
  });

  it('sees that the VPN was switched off meanwhile', async () => {
    await connected();
    vpn.status = 'disconnected'; // no event reaches an app that iOS has stopped
    jest.setSystemTime(Date.now() + 600_000);
    await seconds(1);
    expect(state()).toBe('OFF');
  });

  it('does not let an old answer of iOS overrule a newer event', async () => {
    let answer: (status: TunnelStatus) => void = () => undefined;
    vpn.control.getStatus = () => new Promise((resolve) => (answer = resolve));
    openApp();
    vpn.up();
    answer('disconnected');
    await seconds(3);
    expect(state()).toBe('CONNECTED');
  });
});

describe('switching off', () => {
  it.each<Home>(['passes', 'drops', 'gone'])('works when the home %s', async (home) => {
    await connected();
    vpn.home = home;
    await seconds(40);
    const from = views.length;
    await monitor.switchOff();
    expect(vpn.stops).toBe(1);
    expect(statesSince(from)).toEqual(['DISCONNECTING', 'OFF']);
    await seconds(60);
    expect(state()).toBe('OFF');
    expect(problems).toEqual([]);
  });

  it('never says off about a VPN that is still on', async () => {
    await connected();
    vpn.stopFails = true;
    await monitor.switchOff();
    expect(problems).toEqual(['could-not-switch-off']);
    expect(state()).toBe('CONNECTED');
  });

  it('says it when iOS takes the order and nothing happens', async () => {
    await connected();
    vpn.stopHasNoEffect = true;
    await monitor.switchOff();
    expect(await seconds(14)).toEqual(['DISCONNECTING']);
    await seconds(4);
    expect(problems).toEqual(['could-not-switch-off']);
    expect(state()).toBe('CONNECTED');
  });
});

describe('connecting', () => {
  it('shows it from the tap until the first answer', async () => {
    openApp();
    monitor.connectBegins();
    await seconds(3);
    monitor.connectOrdered();
    vpn.report('connecting');
    await seconds(2);
    vpn.up();
    await seconds(3);
    expect(statesSince(0)).toEqual(['CONNECTING', 'VERIFYING', 'CONNECTED']);
    expect(problems).toEqual([]);
  });

  it('tells the person when the chosen home does not answer', async () => {
    openApp();
    monitor.connectBegins();
    monitor.connectOrdered();
    vpn.report('connecting');
    await seconds(12);
    vpn.report('disconnecting');
    vpn.report('disconnected');
    expect(state()).toBe('OFF');
    await seconds(30);
    expect(problems).toEqual(['could-not-connect']);
  });

  it('does not take the end of an older tunnel for the end of the attempt', async () => {
    openApp();
    monitor.connectBegins();
    vpn.report('invalid');
    vpn.report('disconnected');
    expect(state()).toBe('CONNECTING');
    expect(problems).toEqual([]);
  });

  it('ends when iOS takes the order and nothing happens', async () => {
    openApp();
    monitor.connectBegins();
    monitor.connectOrdered();
    await seconds(16);
    expect(state()).toBe('OFF');
    expect(problems).toEqual(['could-not-connect']);
  });

  it('ends without a word of its own when the screen has said why', async () => {
    openApp();
    monitor.connectBegins();
    monitor.connectEnds();
    expect(state()).toBe('OFF');
    expect(problems).toEqual([]);
  });
});

it('stops asking when the screen is gone', async () => {
  await connected();
  end();
  const { questions } = vpn;
  await seconds(60);
  expect(vpn.questions).toBe(questions);
});
