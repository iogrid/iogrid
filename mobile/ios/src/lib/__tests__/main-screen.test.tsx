// The main screen as a person meets it: what it says, what it does on a tap, what
// VoiceOver says, and whether the words can be read. Screen, monitor and the wrapper
// around the native module are the app's own; the phone, the VPN and our server are played.

import type { ReactElement } from 'react';
import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';

import MainScreen from '@/app/index';
import { Colors } from '@/constants/theme';
import { __reset as __resetStorage, __seed } from '@/lib/mocks/async-storage';
import { __reset, vpn } from '@/lib/mocks/expo-modules-core';
import { __focus } from '@/lib/mocks/expo-router';
import { __alerts, __announced, __setColorScheme } from '@/lib/mocks/react-native';
import { isHost, paleWords, textOf } from './contrast';

jest.mock('react-native-svg', () => ({
  __esModule: true,
  default: 'Svg',
  Circle: 'Circle',
  Path: 'Path',
}));
jest.mock('expo-clipboard', () => ({}));
jest.mock('expo-constants', () => ({ __esModule: true, default: {} }));
jest.mock('@/lib/account', () => ({
  loadOrCreateIdentity: async () => ({ accountNumberRaw: '1', customerId: 'customer' }),
}));

(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;

/** What our server says: the homes in its list (null: no answer), and to a request for one. */
let homes: number | null;
let session: { status: number; body: object };

const aSession = {
  status: 200,
  body: {
    session_id: 'session',
    peer_public_key: 'key of the home',
    peer_endpoint: '192.0.2.7:51820',
    // Both, as our server sends them: the tunnel starts only with the length behind the address.
    inner_ip: '10.66.0.9',
    customer_inner_cidr: '10.66.0.9/32',
  },
};

/** The places the app asked our server for, one after the other. */
let asked: string[];

async function server(url: string, request?: { body?: string }) {
  if (request?.body) asked.push(JSON.parse(request.body).region);
  const { status, body } = url.endsWith('/sessions/mobile')
    ? session
    : {
        status: homes === null ? 500 : 200,
        body: { regions: [{ region: 'eu-1', healthy_providers: homes, total_providers: 3 }] },
      };
  return { ok: status === 200, status, json: async () => body, headers: new Map() };
}

let screen: ReactTestRenderer;

const all = (type: string) => screen.root.findAll((node) => isHost(node) && node.type === type);
const texts = () => all('Text').map(textOf);
const find = (testID: string) =>
  screen.root.findAll((node) => isHost(node) && node.props.testID === testID)[0];
const status = () => textOf(find('status-label'));

async function open() {
  await act(async () => {
    screen = create((<MainScreen />) as ReactElement);
  });
  await seconds(0);
}

async function seconds(n: number) {
  await act(async () => {
    await jest.advanceTimersByTimeAsync(0);
    for (let i = 0; i < n; i += 1) {
      await jest.advanceTimersByTimeAsync(1_000);
      vpn.second();
    }
  });
}

async function tap(testID: string) {
  const { disabled, onPress } = find(testID).props;
  if (disabled) throw new Error(`${testID} cannot be tapped`);
  await act(async () => {
    void onPress();
    await jest.advanceTimersByTimeAsync(0);
  });
}

/** The VPN is up, and answers come back. */
async function connected() {
  vpn.up();
  await open();
  await seconds(3);
  expect(status()).toBe('SECURE CONNECTION');
}

beforeEach(() => {
  jest.useFakeTimers();
  jest.spyOn(console, 'log').mockImplementation(() => undefined);
  jest.spyOn(console, 'warn').mockImplementation(() => undefined);
  jest.spyOn(console, 'error').mockImplementation((message: string) => {
    // React wants another tool for screens in time; that one needs Expo's whole jest set.
    if (!message.includes('react-test-renderer is deprecated')) throw new Error(message);
  });
  globalThis.fetch = server as never;
  __reset();
  __resetStorage();
  __announced.length = 0;
  __alerts.length = 0;
  __setColorScheme('light');
  homes = 2;
  session = aSession;
  asked = [];
});

afterEach(async () => {
  await act(async () => screen.unmount());
  jest.useRealTimers();
});

describe('connecting', () => {
  it('goes from the tap to the first answer and says each step', async () => {
    await open();
    expect(status()).toBe('UNSECURED CONNECTION');
    await tap('connect-button');
    expect(status()).toBe('CREATING SECURE CONNECTION…');
    expect(find('connection-status')).toBeDefined();
    expect(find('connect-button').props.disabled).toBe(true);
    await act(async () => vpn.up());
    expect(status()).toBe('CHECKING THE CONNECTION…');
    expect(find('connect-button').props.disabled).toBe(true);
    await seconds(3);
    expect(status()).toBe('SECURE CONNECTION');
    expect(__announced).toEqual([
      'The VPN is off',
      'Connecting',
      'Checking the connection',
      'Connected',
    ]);
  });

  it('takes two quick taps for one', async () => {
    await open();
    const { onPress } = find('connect-button').props;
    await act(async () => {
      void onPress();
      void onPress();
      await jest.advanceTimersByTimeAsync(0);
    });
    expect(vpn.started).toHaveLength(1);
  });

  it('hands iOS the home of the session, and all traffic of the phone', async () => {
    await open();
    await tap('connect-button');
    expect(vpn.started).toEqual([
      expect.objectContaining({
        peerPublicKey: 'key of the home',
        peerEndpoint: '192.0.2.7:51820',
        customerInnerCIDR: '10.66.0.9/32',
        allowedIPs: '0.0.0.0/0,::/0',
      }),
    ]);
  });

  it('shows the failed step before it says that no home is free, and can try again', async () => {
    session = { status: 503, body: {} };
    await open();
    await tap('connect-button');
    await seconds(1);
    expect(find('connection-step-resolve-peer').props.accessibilityLabel).toContain('failed');
    expect(__alerts).toEqual([]);
    await seconds(1);
    expect(__alerts).toEqual(['Could not connect']);
    expect(vpn.started).toEqual([]);
    session = aSession;
    await tap('connect-button');
    expect(vpn.started).toHaveLength(1);
  });

  it('says so when iOS takes the order and starts nothing', async () => {
    vpn.native.startTunnel = async () => undefined;
    await open();
    await tap('connect-button');
    await seconds(16);
    expect(__alerts).toEqual(['Could not connect']);
    expect(status()).toBe('UNSECURED CONNECTION');
  });

  it('says so also when iOS gives no reason', async () => {
    vpn.native.whyItEnded = () => new Promise(() => undefined);
    await open();
    await tap('connect-button');
    await act(async () => vpn.report('disconnected'));
    await seconds(1);
    expect(__alerts).toEqual(['Could not connect']);
  });
});

describe('another place', () => {
  const inPlace = (region: string) => ({ ...aSession, body: { ...aSession.body, region } });
  /** The person opens the list, chooses, and is back on this screen. */
  const choose = async (region: string) => {
    __seed({ 'iogrid.region.selected': region });
    await act(async () => __focus());
    await seconds(0);
  };

  async function connectedTo(region: string) {
    __seed({ 'iogrid.region.selected': region });
    session = inPlace(region);
    await open();
    await tap('connect-button');
    await act(async () => vpn.up());
    await seconds(3);
    expect(status()).toBe('SECURE CONNECTION');
  }

  it('says where the VPN goes out', async () => {
    await connectedTo('fr-paris');
    expect(textOf(find('connected-city'))).toBe('🇫🇷 Paris, France');
  });

  it('goes there by itself while the VPN is on, with one choice', async () => {
    await connectedTo('fr-paris');
    session = inPlace('jp-tokyo');
    await choose('jp-tokyo');
    expect(vpn.stops).toBe(1);
    expect(vpn.started).toHaveLength(2);
    expect(asked).toEqual(['fr-paris', 'jp-tokyo']);
    await act(async () => vpn.up());
    await seconds(3);
    expect(status()).toBe('SECURE CONNECTION');
    expect(textOf(find('connected-city'))).toBe('🇯🇵 Tokyo, Japan');
    await seconds(60);
    expect(vpn.started).toHaveLength(2);
  });

  it('stays where it is when the same place is chosen, or the list only looked at', async () => {
    await connectedTo('fr-paris');
    await choose('fr-paris');
    expect([vpn.stops, vpn.started.length]).toEqual([0, 1]);
  });

  it('only remembers the choice while the VPN is off', async () => {
    await open();
    await choose('jp-tokyo');
    expect(texts()).toContain('🇯🇵 Tokyo, Japan');
    await seconds(5);
    expect([vpn.stops, vpn.started.length]).toEqual([0, 0]);
  });

  it('does not connect later when iOS did not switch the VPN off', async () => {
    await connectedTo('fr-paris');
    const { stopTunnel } = vpn.native;
    vpn.native.stopTunnel = () => Promise.reject(new Error('LOAD_FAILED'));
    await choose('jp-tokyo');
    expect(__alerts).toEqual(['The VPN is still on']);
    vpn.native.stopTunnel = stopTunnel;
    await tap('disconnect-button');
    await seconds(5);
    expect([status(), vpn.started.length]).toEqual(['UNSECURED CONNECTION', 1]);
  });

  it('still knows the place after the app was closed', async () => {
    __seed({ 'iogrid.region.selected': 'fr-paris', 'iogrid.region.connected': 'fr-paris' });
    vpn.up();
    await open();
    await seconds(3);
    expect(textOf(find('connected-city'))).toBe('🇫🇷 Paris, France');
    expect([vpn.stops, vpn.started.length]).toEqual([0, 0]);
  });
});

describe('homes', () => {
  it('says before the person connects that none is online, and looks again by itself', async () => {
    homes = 0;
    await open();
    expect(texts()).toContain('No home is online at the moment');
    expect(__announced).toEqual(['The VPN is off', 'No home is online at the moment']);
    homes = 1;
    await seconds(30);
    expect(find('connection-notice')).toBeUndefined();
  });

  it('says nothing about homes when our server does not answer', async () => {
    homes = null;
    await open();
    expect(find('connection-notice')).toBeUndefined();
  });
});

describe('a VPN that is up', () => {
  it('shows the bytes of each direction', async () => {
    await connected();
    vpn.traffic = 1_000_000;
    await seconds(1);
    const [down, up] = texts().filter((text) => /^[↓↑]/.test(text));
    expect(down).toMatch(/^↓ (4\.0|3\.8) MB/);
    expect(up).toMatch(/^↑ (1\.0|977|976)/);
  });

  it('says that nothing gets through, offers the way out, and says when it is back', async () => {
    await connected();
    vpn.home = 'gone';
    await seconds(30);
    expect(status()).toBe('NOTHING GETS THROUGH');
    expect(texts()).toContain('No connection through the VPN at the moment');
    expect(find('connect-button').props.disabled).toBe(true);
    expect(find('disconnect-button')).toBeUndefined();
    expect(all('Circle')[0].props.stroke).toBe(Colors.light.warning);
    vpn.home = 'passes';
    await seconds(12);
    expect(status()).toBe('SECURE CONNECTION');
    expect(find('connection-notice')).toBeUndefined();
    expect(__announced).toEqual([
      'Checking the connection',
      'Connected',
      'No connection through the VPN at the moment',
      'Connected',
    ]);
  });

  it.each([-1, 1])('does not mind a clock that is set by %d hours', async (hours) => {
    await connected();
    __announced.length = 0;
    jest.setSystemTime(Date.now() + hours * 3_600_000);
    await seconds(60);
    expect(__announced).toEqual([]);
    vpn.home = 'gone';
    await seconds(26);
    expect(status()).toBe('NOTHING GETS THROUGH');
  });

  it('lets VoiceOver speak only when something changes', async () => {
    await connected();
    vpn.traffic = 1_000;
    __announced.length = 0;
    await seconds(3_600);
    expect(__announced).toEqual([]);
  });

  it.each([
    ['disconnect-button', 'passes'],
    ['connect-button', 'passes'],
    ['switch-off-button', 'gone'],
  ] as const)('can be switched off without our server (%s, the home %s)', async (button, home) => {
    await connected();
    vpn.home = home;
    globalThis.fetch = (() => Promise.reject(new Error('no server'))) as never;
    await seconds(30);
    await tap(button);
    expect(vpn.stops).toBe(1);
    expect(status()).toBe('UNSECURED CONNECTION');
    expect(__announced.slice(-1)).toEqual(['The VPN is off']);
  });

  it('says that it is still on when iOS does not switch it off', async () => {
    await connected();
    vpn.native.stopTunnel = () => Promise.reject(new Error('LOAD_FAILED'));
    await tap('disconnect-button');
    expect(__alerts).toEqual(['The VPN is still on']);
    expect(status()).toBe('SECURE CONNECTION');
  });

  it('is never called off while iOS does not say so', async () => {
    vpn.up();
    vpn.native.getStatus = () => Promise.reject(new Error('LOAD_FAILED'));
    await open();
    expect(status()).toBe('CHECKING THE CONNECTION…');
    await seconds(15);
    expect(status()).toBe('VPN STATE UNKNOWN');
    expect(texts()).toContain('The iPhone does not say whether the VPN is on');
    expect(find('connect-button').props.disabled).toBe(true);
  });
});

describe('words that can be read (WCAG 2.2, 1.4.3)', () => {
  it.each(['light', 'dark'] as const)('has a contrast of 4.5 in every state (%s)', async (scheme) => {
    __setColorScheme(scheme);
    const seen: string[] = [];
    const look = () => {
      seen.push(status());
      expect([status(), paleWords(screen.root)]).toEqual([status(), []]);
    };
    homes = 0;
    session = { status: 503, body: {} };
    await open();
    look();
    await tap('connect-button');
    look(); // with a failed step
    await seconds(2);
    session = aSession;
    await tap('connect-button');
    look();
    await act(async () => vpn.up());
    look();
    await seconds(3);
    look();
    vpn.home = 'gone';
    await seconds(30);
    look();
    vpn.native.stopTunnel = async () => undefined;
    await tap('switch-off-button');
    look();
    vpn.native.getStatus = () => Promise.reject(new Error('LOAD_FAILED'));
    await seconds(30);
    look();
    expect(seen).toEqual([
      'UNSECURED CONNECTION',
      'CREATING SECURE CONNECTION…',
      'CREATING SECURE CONNECTION…',
      'CHECKING THE CONNECTION…',
      'SECURE CONNECTION',
      'NOTHING GETS THROUGH',
      'SWITCHING THE VPN OFF…',
      'VPN STATE UNKNOWN',
    ]);
  });
});
