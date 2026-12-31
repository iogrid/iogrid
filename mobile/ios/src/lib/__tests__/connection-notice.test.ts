// The plain words of the main screen about the VPN, and when they are there.

import type { RegionRow } from '@/lib/coordinator';
import type { TunnelState } from '@/lib/connection-gate';
import { connectionNotice, couldNotConnect, homesOnline, noHomeFree } from '@/lib/connection-notice';

const region = (name: string, healthyProviders: number, totalProviders = 3): RegionRow => ({
  region: name,
  healthyProviders,
  totalProviders,
});

describe('homesOnline', () => {
  it('sees that none is there: an empty list, or only homes that are away', () => {
    expect(homesOnline([], null)).toBe('none');
    expect(homesOnline([], 'eu-1')).toBe('none');
    expect(homesOnline([region('eu-1', 0)], null)).toBe('none');
  });

  it('looks at the region the person chose', () => {
    const list = [region('eu-1', 2), region('us-1', 0)];
    expect(homesOnline(list, null)).toBe('some');
    expect(homesOnline(list, 'eu-1')).toBe('some');
    expect(homesOnline(list, 'us-1')).toBe('none-in-region');
    expect(homesOnline(list, 'jp-1')).toBe('none-in-region');
  });
});

describe('connectionNotice', () => {
  it('says before connecting that no home is online', () => {
    expect(connectionNotice('OFF', 'none')?.title).toBe('No home is online at the moment');
    expect(connectionNotice('OFF', 'none-in-region')?.text).toContain('choose another');
  });

  it('says nothing about homes it does not know of, or that are there', () => {
    expect(connectionNotice('OFF', 'unknown')).toBeNull();
    expect(connectionNotice('OFF', 'some')).toBeNull();
  });

  it('says what is wrong, what the app does and what the person can do', () => {
    const notice = connectionNotice('NO_CONNECTION', 'unknown');
    expect(notice?.title).toBe('No connection through the VPN at the moment');
    expect(notice?.text).toContain('keeps trying');
    expect(notice?.text).toContain('off and connecting again may bring another home');
  });

  it('says where the state of the VPN stands when iOS does not tell the app', () => {
    expect(connectionNotice('UNREADABLE', 'none')?.text).toContain('iPhone settings');
  });

  it('is quiet while the VPN works or is on its way', () => {
    const states: TunnelState[] = [
      'READING',
      'CONNECTING',
      'VERIFYING',
      'CONNECTED',
      'DISCONNECTING',
    ];
    for (const state of states) expect(connectionNotice(state, 'none')).toBeNull();
  });
});

it('names the region only when the person chose one', () => {
  expect(noHomeFree(null).text).not.toContain('region');
  expect(noHomeFree('eu-1').text).toContain('region you chose');
});

describe('a VPN that did not start', () => {
  it('blames the place only when that one was silent', () => {
    const silent = { domain: 'io.iogrid.tunnel', code: 4, text: 'no handshake' };
    expect(couldNotConnect(silent).text).toContain('place does not answer');
    const ownFault = { domain: 'io.iogrid.tunnel', code: 2, text: 'invalid inner CIDR' };
    expect(couldNotConnect(ownFault).text).not.toContain('answer');
    expect(couldNotConnect(ownFault).text).toContain('invalid inner CIDR (io.iogrid.tunnel 2)');
    // The number 4 of iOS means something else.
    const ofIOS = { domain: 'NEVPNConnectionErrorDomain', code: 4, text: 'No network' };
    expect(couldNotConnect(ofIOS).text).toContain('No network');
  });

  it('says that it is off, also without a reason', () => {
    expect(couldNotConnect(null).text).toBe(
      'The VPN did not start, and it is off. Please try again.',
    );
  });
});
