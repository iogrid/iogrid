// Can the words of each page be read, on a light and on a dark phone (WCAG 2.2, 1.4.3)?
// The main screen has more states than all others together: main-screen.test.tsx.

import { readdirSync } from 'node:fs';
import { join } from 'node:path';
import type { ComponentType, ReactElement } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';

import ConnectWallet from '@/app/(onboarding)/connect-wallet';
import Privacy from '@/app/(onboarding)/privacy';
import SignInWithApple from '@/app/(onboarding)/sign-in-with-apple';
import Welcome from '@/app/(onboarding)/welcome';
import Regions from '@/app/regions';
import Settings from '@/app/settings';
import TopUp from '@/app/topup';
import { __reset, __seed } from '@/lib/mocks/async-storage';
import { __setColorScheme } from '@/lib/mocks/react-native';
import { isHost, paleWords, words } from './contrast';

jest.mock('react-native-svg', () => ({
  __esModule: true,
  default: 'Svg',
  Circle: 'Circle',
  Path: 'Path',
  Rect: 'Rect',
}));
jest.mock('@/lib/auth', () => ({
  AuthError: class extends Error {},
  signInWithApple: () => Promise.reject(new Error('no network')),
}));

(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;

let screen: ReactTestRenderer;

async function open(Page: ComponentType) {
  await act(async () => {
    screen = create((<Page />) as ReactElement);
  });
}

const find = (testID: string) =>
  screen.root.findAll((node) => isHost(node) && node.props.testID === testID)[0];
const tap = (testID: string) => act(async () => void find(testID).props.onPress());

/** `sample` is on the screen, which shows that it is in the wanted state; no word is pale. */
function look(sample: string) {
  expect(words(screen.root).map(([text]) => text)).toContain(sample);
  expect([sample, paleWords(screen.root)]).toEqual([sample, []]);
}

const server = (answer: object) => {
  globalThis.fetch = (async () => answer) as never;
};

const visits: Record<string, () => Promise<void>> = {
  'settings.tsx': async () => {
    await open(Settings);
    look('Sign out');
    look('Coming soon');
  },
  'regions.tsx': async () => {
    server({ ok: false, status: 500 });
    await open(Regions);
    look("Couldn't fetch the full region list. Only the default option is available. Pull down to retry.");
    look('Search countries or cities');
    look('✓');
    await act(async () => find('regions-search').props.onChangeText('ger'));
    look('ger');
  },
  'regions.tsx, a chosen city': async () => {
    const regions = ['de-fra-1', 'de-ber-1'].map((region) => ({
      region,
      healthy_providers: 1,
      total_providers: 2,
    }));
    server({ ok: true, status: 200, json: async () => ({ regions }) });
    __seed({ 'iogrid.region.selected': 'de-fra-1' });
    await open(Regions);
    look('EUROPE');
    await tap('region-country-de');
    look('Fra 1');
    look('✓');
  },
  'topup.tsx': async () => {
    await open(TopUp);
    look('Powered by Ping');
    look('amount');
    await act(async () => find('topup-custom-input').props.onChangeText('700'));
    look('700');
    look('≈ $7.00');
  },
  '(onboarding)/welcome.tsx': async () => {
    await open(Welcome);
    look('Continue');
  },
  '(onboarding)/privacy.tsx': async () => {
    await open(Privacy);
    look('No logs');
  },
  '(onboarding)/sign-in-with-apple.tsx': async () => {
    await open(SignInWithApple);
    await tap('sign-in-with-apple-button');
    look('Apple sign-in failed. Please try again.');
  },
  '(onboarding)/connect-wallet.tsx': async () => {
    await open(ConnectWallet);
    look('Continue');
  },
};

beforeEach(() => {
  __reset();
  jest.spyOn(console, 'error').mockImplementation((message: string) => {
    if (!message.includes('react-test-renderer is deprecated')) throw new Error(message);
  });
});

afterEach(() => act(async () => screen.unmount()));

describe.each(['light', 'dark'] as const)('on a %s phone', (scheme) => {
  it.each(Object.entries(visits))('every word can be read: %s', async (_, visit) => {
    __setColorScheme(scheme);
    await visit();
  });
});

it('looks at every page of the app', () => {
  const pages = readdirSync(join(__dirname, '../../app'), { recursive: true }) as string[];
  // Not the main screen (above), and not the layouts, which have no words of their own.
  const others = pages.filter((page) => page.endsWith('.tsx') && !/^index|_layout/.test(page));
  expect(others.length).toBeGreaterThan(0);
  expect(others.filter((page) => !(page in visits))).toEqual([]);
});
