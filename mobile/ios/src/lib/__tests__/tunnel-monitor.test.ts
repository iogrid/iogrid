// What a person sees about the VPN, second by second. The phone, the home and WireGuard
// are played by src/lib/mocks/expo-modules-core.ts; everything that decides is the app's
// own code.

import { TunnelControl, type TunnelStatus } from 'iogrid-tunnel-control';
import type { TunnelState } from '@/lib/connection-gate';
import { __reset, vpn, type Home } from '@/lib/mocks/expo-modules-core';
import {
  FIRST_VIEW,
  TunnelMonitor,
  type TunnelProblem,
  type TunnelView,
} from '@/lib/tunnel-monitor';

const HOUR_MS = 3_600_000;

let monitor: TunnelMonitor;
let views: TunnelView[];
let problems: TunnelProblem[];
let end: () => void;

const state = (): TunnelState => (views[views.length - 1] ?? FIRST_VIEW).state;
const received = () => views[views.length - 1].receivedBytes;
const withoutRepeats = (states: TunnelState[]) => states.filter((s, i) => s !== states[i - 1]);
/** Every state on the screen from the view number `from` on, without repeats in a row. */
const statesSince = (from: number) => withoutRepeats(views.slice(from).map((v) => v.state));

/** Lets seconds pass and returns the states that were on the screen. */
async function seconds(n: number): Promise<TunnelState[]> {
  const before = views.length;
  const first = state();
  for (let i = 0; i < n; i += 1) {
    await jest.advanceTimersByTimeAsync(1_000);
    vpn.second();
  }
  return withoutRepeats([first, ...statesSince(before)]);
}

/** The seconds until the screen says `wanted`. */
async function secondsUntil(wanted: TunnelState): Promise<number> {
  let n = 0;
  for (; state() !== wanted && n < 200; n += 1) await seconds(1);
  return n;
}

async function openApp() {
  views = [];
  problems = [];
  monitor = new TunnelMonitor({
    control: TunnelControl,
    now: () => vpn.now(),
    onView: (view) => views.push(view),
    onProblem: (problem) => problems.push(problem),
  });
  end = monitor.start();
  await jest.advanceTimersByTimeAsync(0);
}

async function connected() {
  await openApp();
  vpn.up();
  await seconds(3);
  expect(state()).toBe('CONNECTED');
}

beforeEach(() => {
  jest.useFakeTimers({ now: new Date('2026-01-01T12:00:00Z') });
  __reset();
});

afterEach(() => {
  end();
  jest.useRealTimers();
});

describe('while answers come back', () => {
  it('says Connected after the first answer, not after the handshake', async () => {
    await openApp();
    await seconds(60); // silence from before the tunnel counts for nothing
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

  it('stays Connected while the tunnel takes a new address', async () => {
    vpn.traffic = 1_000;
    await connected();
    const from = views.length;
    vpn.report('reasserting');
    vpn.report('connected');
    await seconds(2);
    expect(statesSince(from)).toEqual(['CONNECTED']);
  });

  it('asks nothing while the phone has answers of its own', async () => {
    await connected();
    vpn.traffic = 1_000;
    await seconds(2);
    const { questions } = vpn;
    await seconds(120);
    expect(vpn.questions).toBe(questions);
  });

  it('asks nothing while the VPN is off', async () => {
    await connected();
    await monitor.switchOff();
    expect(state()).toBe('OFF');
    const { questions } = vpn;
    await seconds(120);
    expect(vpn.questions).toBe(questions); // it would leave the phone beside the tunnel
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

  it.each<Home>(['gone', 'drops'])(
    'says so within 25 seconds on a phone that sends nothing itself (%s)',
    async (home) => {
      const took: number[] = [];
      for (let quiet = 0; quiet < 12; quiet += 1) {
        __reset();
        await connected();
        await seconds(quiet);
        vpn.home = home;
        took.push(await secondsUntil('NO_CONNECTION'));
        end();
      }
      // One second more, because that is how often the app looks.
      expect(Math.max(...took)).toBeLessThanOrEqual(26);
    },
  );

  it('says so within 25 seconds when its own question never leaves the phone', async () => {
    await connected();
    vpn.home = 'drops';
    vpn.native.ask = () => undefined;
    expect(await secondsUntil('NO_CONNECTION')).toBeLessThanOrEqual(26);
  });

  it('does not check for longer than 25 seconds', async () => {
    vpn.native.ask = () => undefined;
    await openApp();
    vpn.up();
    expect(await seconds(24)).toEqual(['VERIFYING']);
    expect(await seconds(2)).toEqual(['VERIFYING', 'NO_CONNECTION']);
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
    expect(await seconds(8)).toEqual(['NO_CONNECTION', 'VERIFYING', 'CONNECTED']);
  });

  it('never says Connected about a home that has passed nothing on', async () => {
    vpn.home = 'drops';
    await openApp();
    vpn.up();
    await seconds(120);
    expect(statesSince(0)).toEqual(['OFF', 'VERIFYING', 'NO_CONNECTION']);
  });
});

describe('a person who sets the clock of the phone', () => {
  it.each([-HOUR_MS, HOUR_MS])('changes nothing by %d ms', async (by) => {
    await connected();
    jest.setSystemTime(Date.now() + by);
    expect(await seconds(300)).toEqual(['CONNECTED']);
    vpn.traffic = 1_000;
    await seconds(2);
    vpn.home = 'gone';
    expect(await secondsUntil('NO_CONNECTION')).toBe(16);
  });

  it('changes nothing for an app that is opened later', async () => {
    vpn.up();
    jest.setSystemTime(Date.now() + HOUR_MS);
    await openApp();
    await seconds(3);
    expect(statesSince(0)).toEqual(['VERIFYING', 'CONNECTED']);
  });
});

describe('an app that was away', () => {
  it('finds the tunnel that is up already', async () => {
    vpn.up();
    await openApp();
    await seconds(4);
    expect(statesSince(0)).toEqual(['VERIFYING', 'CONNECTED']);
  });

  it('believes neither old answers nor old silence after ten minutes off the screen', async () => {
    await connected();
    vpn.home = 'drops';
    vpn.sleep(600_000);
    expect(await seconds(10)).toEqual(['CONNECTED', 'VERIFYING']);
    vpn.home = 'passes';
    await seconds(10);
    expect(state()).toBe('CONNECTED');

    vpn.home = 'gone';
    await seconds(30);
    expect(state()).toBe('NO_CONNECTION');
    vpn.home = 'passes';
    vpn.sleep(600_000);
    expect(await seconds(10)).toEqual(['NO_CONNECTION', 'VERIFYING', 'CONNECTED']);
  });

  it('does not call a healthy tunnel silent when a reading or an event wakes it', async () => {
    await connected();
    const from = views.length;
    vpn.sleep(600_000);
    vpn.second();
    await seconds(5);
    vpn.sleep(600_000);
    vpn.report('reasserting');
    vpn.report('connected');
    await seconds(5);
    expect(statesSince(from)).toEqual(['VERIFYING', 'CONNECTED', 'VERIFYING', 'CONNECTED']);
  });

  it('takes no answer from a reading that was made before and arrives after', async () => {
    await connected();
    vpn.home = 'drops';
    const early = vpn.reading(); // iOS stops the app before it gets this
    vpn.sleep(600_000);
    jest.setSystemTime(Date.now() + 600_000);
    const from = views.length;
    vpn.send('stats', early);
    await seconds(30);
    expect(statesSince(from)).toEqual(['VERIFYING', 'NO_CONNECTION']);
  });

  it('sees that the VPN was switched off meanwhile', async () => {
    await connected();
    vpn.status = 'disconnected'; // no event reaches an app that iOS has stopped
    vpn.sleep(600_000);
    await seconds(1);
    expect(state()).toBe('OFF');
    expect(problems).toEqual([]);
  });

  it('asks iOS before it says that an order had no effect', async () => {
    await connected();
    vpn.native.stopTunnel = async () => undefined;
    void monitor.switchOff();
    await seconds(1);
    vpn.status = 'disconnected';
    vpn.sleep(60_000);
    await seconds(3);
    expect([state(), problems]).toEqual(['OFF', []]);

    monitor.connectBegins();
    monitor.connectOrdered();
    vpn.status = 'connected';
    vpn.sleep(60_000);
    await seconds(1);
    expect([state(), problems]).toEqual(['VERIFYING', []]);
  });

  it('does not let an old answer of iOS overrule a newer event', async () => {
    let answer: (status: TunnelStatus) => void = () => undefined;
    vpn.native.getStatus = () => new Promise((resolve) => (answer = resolve));
    await openApp();
    vpn.up();
    answer('disconnected');
    await seconds(3);
    expect(state()).toBe('CONNECTED');
  });
});

describe('when iOS does not say whether the VPN is on', () => {
  it('asks again until it does, and never says off before', async () => {
    vpn.up();
    let looks = 0;
    vpn.native.getStatus = async () => {
      looks += 1;
      if (looks < 4) throw new Error('LOAD_FAILED');
      return vpn.status;
    };
    await openApp();
    expect(await seconds(6)).toEqual(['READING', 'VERIFYING', 'CONNECTED']);
    expect(looks).toBe(4);
  });

  it.each<[string, () => Promise<string>]>([
    ['refuses', () => Promise.reject(new Error('LOAD_FAILED'))],
    ['is silent', () => new Promise(() => undefined)],
  ])('says so after 15 seconds (iOS %s)', async (_, getStatus) => {
    vpn.up();
    vpn.native.getStatus = getStatus;
    await openApp();
    expect(await seconds(14)).toEqual(['READING']);
    expect(await seconds(60)).toEqual(['READING', 'UNREADABLE']);
    expect(monitor.connectBegins()).toBe(false);
  });

  it('does not call the VPN off because it was off before the app was away', async () => {
    await openApp();
    vpn.status = 'connected';
    vpn.native.getStatus = () => Promise.reject(new Error('LOAD_FAILED'));
    vpn.sleep(600_000);
    expect(await seconds(3)).toEqual(['OFF', 'READING']);
  });

  it('does not hold on to what it knew before it was away', async () => {
    await connected();
    vpn.native.getStatus = () => new Promise(() => undefined);
    vpn.sleep(600_000);
    expect(await seconds(20)).toEqual(['CONNECTED', 'VERIFYING', 'CONNECTED', 'READING', 'UNREADABLE']);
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
    vpn.native.stopTunnel = () => Promise.reject(new Error('LOAD_FAILED'));
    await monitor.switchOff();
    expect(problems).toEqual(['could-not-switch-off']);
    expect(state()).toBe('CONNECTED');
  });

  it('says it when iOS takes the order and nothing happens', async () => {
    await connected();
    vpn.native.stopTunnel = async () => undefined;
    await monitor.switchOff();
    const { questions } = vpn;
    expect(await seconds(14)).toEqual(['DISCONNECTING']);
    expect(vpn.questions).toBe(questions); // nothing is asked meanwhile
    await seconds(4);
    expect(problems).toEqual(['could-not-switch-off']);
    expect(state()).toBe('CONNECTED');
  });
});

describe('connecting', () => {
  it('shows it from the tap until the first answer', async () => {
    await openApp();
    expect(monitor.connectBegins()).toBe(true);
    expect(monitor.connectBegins()).toBe(false); // a second tap starts nothing
    await seconds(3);
    monitor.connectOrdered();
    vpn.report('connecting');
    await seconds(2);
    vpn.up();
    await seconds(3);
    expect(statesSince(0)).toEqual(['OFF', 'CONNECTING', 'VERIFYING', 'CONNECTED']);
    vpn.report('disconnected');
    expect(state()).toBe('OFF');
    expect(problems).toEqual([]); // that was the end of a VPN, not of an attempt
  });

  it('tells the person when the chosen home does not answer', async () => {
    await openApp();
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
    await openApp();
    monitor.connectBegins();
    vpn.report('invalid');
    vpn.report('disconnected');
    expect(state()).toBe('CONNECTING');
    expect(problems).toEqual([]);
  });

  it('ends when iOS takes the order and nothing happens', async () => {
    await openApp();
    monitor.connectBegins();
    monitor.connectOrdered();
    await seconds(16);
    expect(state()).toBe('OFF');
    expect(problems).toEqual(['could-not-connect']);
  });

  it('ends without a word of its own when the screen has said why', async () => {
    await openApp();
    monitor.connectBegins();
    monitor.connectEnds();
    expect(state()).toBe('OFF');
    expect(problems).toEqual([]);
  });
});

it('stops asking and listening when the screen is gone', async () => {
  await connected();
  end();
  const { questions } = vpn;
  await seconds(60);
  expect(vpn.questions).toBe(questions);
  expect(vpn.listening).toBe(0);
});
