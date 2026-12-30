// An app for our own iPhones (scripts/build-for-iphone.sh) has only the right for the tunnel:
// no page may offer what needs an account, and the first pages lead straight to the VPN.

import type { ComponentType, ReactElement } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';

import Privacy from '@/app/(onboarding)/privacy';
import Welcome from '@/app/(onboarding)/welcome';
import MainScreen from '@/app/index';
import Settings from '@/app/settings';
import { __getStore, __reset } from '@/lib/mocks/async-storage';
import { __getRouter, __reset as __resetRouter } from '@/lib/mocks/expo-router';
import { isHost, textOf } from './contrast';

jest.mock('react-native-svg', () => ({
  __esModule: true,
  default: 'Svg',
  Circle: 'Circle',
  Path: 'Path',
  Rect: 'Rect',
}));
jest.mock('expo-clipboard', () => ({}));
jest.mock('expo-constants', () => ({
  __esModule: true,
  default: { expoConfig: { version: '1.1.0', extra: { accounts: false } } },
}));
jest.mock('@/lib/account', () => ({ loadOrCreateIdentity: async () => ({}) }));

(globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;

let screen: ReactTestRenderer;
const texts = () =>
  screen.root.findAll((node) => isHost(node) && node.type === 'Text').map(textOf);

async function open(Page: ComponentType) {
  await act(async () => {
    screen = create((<Page />) as ReactElement);
  });
}

beforeEach(() => {
  __reset();
  __resetRouter();
  globalThis.fetch = (async () => ({ ok: true, status: 200, json: async () => ({}) })) as never;
  jest.spyOn(console, 'error').mockImplementation(() => undefined);
});
afterEach(() => act(async () => screen.unmount()));

it.each([
  ['welcome', Welcome],
  ['privacy', Privacy],
  ['main', MainScreen],
  ['settings', Settings],
] as const)('offers nothing that needs an account: %s', async (_, Page) => {
  await open(Page);
  expect(texts().length).toBeGreaterThan(2);
  expect(texts().filter((text) => /apple|wallet|\$grid|top up|sign|quota/i.test(text))).toEqual([]);
});

it.each([
  ['welcome', Welcome, 'onboarding-skip'],
  ['privacy', Privacy, 'onboarding-sign-in-apple'],
] as const)('goes on to the VPN itself: %s', async (_, Page, button) => {
  await open(Page);
  const { onPress } = screen.root.findAll(
    (node) => isHost(node) && node.props.testID === button,
  )[0].props;
  await act(async () => onPress());
  expect(__getStore().get('iogrid.onboarded')).toBe('1');
  expect(__getRouter().replace).toEqual(['/']);
});

it('says its version, and has no switch that does nothing', async () => {
  await open(Settings);
  expect(texts()).toContain('1.1.0');
  expect(screen.root.findAll((node) => node.props.accessibilityRole === 'switch')).toEqual([]);
});
